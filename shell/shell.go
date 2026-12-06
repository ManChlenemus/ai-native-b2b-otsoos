// Package shell builds argument lists for shells installed in the target image.
package shell

// Launcher contains the executable and flags that precede a script.
type Launcher []string

func POSIX() Launcher { return Launcher{"/bin/sh", "-c"} }
func PowerShell() Launcher {
	return Launcher{"pwsh", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command"}
}

// Command passes script verbatim as one argument to the target shell.
func (l Launcher) Command(script string) []string {
	args := make([]string, len(l)+1)
	copy(args, l)
	args[len(l)] = script
	return args
}
