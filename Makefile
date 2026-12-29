PI ?= admin@superstrika.local
PI_DIR ?= Superstrika-console
PYTHON ?= python3
GO_FLAGS = -trimpath -ldflags="-s -w"

.PHONY: build pi deploy fake test
build:
	go build $(GO_FLAGS) -o bin/superstrika-console .

# For the Pi, 64 and 32 bit
pi:
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build $(GO_FLAGS) -o bin/superstrika-console-arm64 .
	CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=6 go build $(GO_FLAGS) -o bin/superstrika-console-arm .

# Copies the program to the Pi. Your settings there (data/) stay.
deploy: pi
	rsync -av --exclude data --exclude .git --exclude .claude --exclude .DS_Store --exclude __pycache__ \
		--exclude /bin/superstrika-console ./ $(PI):$(PI_DIR)/

# Runs on this computer with simulated hardware
fake: build
	./bin/superstrika-console --fake

# PYTHON needs OpenCV. With Python 3.10+, ultralytics and onnxruntime it also tests the real models.
test:
	go vet ./... && go test -race ./...
	PYTHONDONTWRITEBYTECODE=1 $(PYTHON) -m unittest discover helpers/tests
