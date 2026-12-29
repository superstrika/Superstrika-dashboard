//go:build !linux

package hw

import "errors"

func diskFree(string) float64                    { return 0 }
func scanI2C(string, int) ([]Device, error)      { return nil, errors.New("I2C needs Linux") }
func readADC(int, int, []int) ([]float64, error) { return nil, errors.New("I2C needs Linux") }
func waitAlarm(string, func(bool)) error         { return errors.New("needs Linux") }
