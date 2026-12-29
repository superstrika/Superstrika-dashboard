// Superstrika Dashboard: a web dashboard for the robot that stays out of the robot's way.
package main

import (
	"bufio"
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"superstrika/console/internal/config"
	"superstrika/console/internal/runner"
	"superstrika/console/internal/server"
)

//go:embed web
var web embed.FS

func main() {
	log.SetFlags(0) // systemd adds the time
	data := flag.String("data", "", "folder for settings (default: data next to the program folder)")
	helpers := flag.String("helpers", "", "folder with the Python helpers (default: helpers next to the program folder)")
	fake := flag.Bool("fake", false, "simulate the hardware")
	setPassword := flag.Bool("set-password", false, "read a new password and exit")
	port := flag.Int("port", 0, "use this port instead of the one in the settings")
	flag.Parse()

	root := findRoot()
	if *data == "" {
		*data = filepath.Join(root, "data")
	}
	if *helpers == "" {
		*helpers = filepath.Join(root, "helpers")
	}
	store, err := config.Open(*data)
	if err != nil {
		log.Fatal(err)
	}
	if *setPassword {
		if err := askPassword(store); err != nil {
			log.Fatal(err)
		}
		return
	}
	if !store.HasPassword() {
		log.Fatal("There is no password yet. Run this program with --set-password first.")
	}
	if _, err := os.Stat(filepath.Join(*helpers, "launch.py")); err != nil {
		log.Fatal("The helpers folder was not found: ", err)
	}

	// Small on purpose: this shares the Pi with the robot.
	runtime.GOMAXPROCS(2)
	debug.SetGCPercent(50)
	debug.SetMemoryLimit(32 << 20)
	if err := runner.SetupGroups(); err != nil {
		log.Print("CPU priority: ", err)
	}

	runtimeDir := os.Getenv("RUNTIME_DIRECTORY")
	if runtimeDir == "" {
		runtimeDir = *data
	}
	files, _ := fs.Sub(web, "web")
	s := server.New(store, *fake, *helpers, runtimeDir, files)
	s.Recover()
	boot := s.HW.WatchBoot(*data, store.Get().RebootAlert)
	go s.HW.WatchVoltage(func() bool { return store.Get().LowVoltageAlert })

	go s.Power.Watch()

	if *port == 0 {
		*port = store.Get().Port
	}
	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", *port))
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("Superstrika Dashboard is ready on port %d", *port)
	web := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 16 << 10}
	stop, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	go func() {
		<-stop.Done()
		web.Close()
	}()
	if err := web.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		log.Print(err)
	}
	s.Close()
	boot.Close()
}

// findRoot returns the folder that holds helpers/: the program's folder, the one above, or the
// current one.
func findRoot() string {
	var places []string
	if exe, err := os.Executable(); err == nil {
		if exe, err = filepath.EvalSymlinks(exe); err == nil {
			places = append(places, filepath.Dir(exe), filepath.Dir(filepath.Dir(exe)))
		}
	}
	here, _ := os.Getwd()
	places = append(places, here)
	for _, p := range places {
		if _, err := os.Stat(filepath.Join(p, "helpers", "launch.py")); err == nil {
			return p
		}
	}
	return here
}

func askPassword(store *config.Store) error {
	hidden := func(on string) {
		c := exec.Command("stty", on)
		c.Stdin = os.Stdin
		c.Run() // fails when the password is piped in, which is fine
	}
	in := bufio.NewReader(os.Stdin)
	fmt.Printf("New dashboard password (at least %d characters): ", config.MinPassword)
	hidden("-echo")
	line, _ := in.ReadString('\n')
	hidden("echo")
	fmt.Println()
	if err := store.SetPassword(strings.TrimRight(line, "\r\n")); err != nil {
		return err
	}
	fmt.Println("Password saved.")
	return nil
}
