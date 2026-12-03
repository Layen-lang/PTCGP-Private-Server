package main

import (
	"fmt"
	"syscall"
)

func requireRoot() error                       { return fmt.Errorf("phone relay only") }
func socketMark(syscall.RawConn, string) error { return fmt.Errorf("phone relay only") }
