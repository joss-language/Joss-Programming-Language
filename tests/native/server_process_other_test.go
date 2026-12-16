//go:build !unix

package native_test

import "os/exec"

func prepareTestServer(cmd *exec.Cmd)         {}
func terminateTestServer(cmd *exec.Cmd) error { return cmd.Process.Kill() }
