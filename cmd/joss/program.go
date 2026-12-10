package main

import (
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

func waitForDesktopProgram(cmd *exec.Cmd) error {
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(interrupts)
	child, err := startManagedServerChild(cmd)
	if err != nil {
		return err
	}
	defer listenForCLIShutdown()()
	select {
	case err := <-child.done:
		return err
	case <-cliShutdownRequested:
	case <-interrupts:
	}
	stopManagedServerChild(child)
	return nil
}
