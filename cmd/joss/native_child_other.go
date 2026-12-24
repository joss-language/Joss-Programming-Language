//go:build !linux

package main

import "os/exec"

// Other hosts use the signal forwarding in executeLinkedNativeJIT.
func bindNativeChildLifetime(*exec.Cmd) func() { return func() {} }
