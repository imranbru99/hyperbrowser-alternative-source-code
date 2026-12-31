//go:build !unix

package stand

import "os/exec"

const canRun = false

func group(*exec.Cmd)            {}
func endGroup(int)               {}
func members(int) []int          { return nil }
func memory(int) int64           { return 0 }
func sweep(string) int           { return 0 }
func only(string) (func(), bool) { return func() {}, true }
