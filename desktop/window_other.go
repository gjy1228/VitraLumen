//go:build !windows

package main

func runNativeWindow(url string) bool { return false }

func attachParentConsole() {}

func runCLIRender(url string, scale float64) (string, error) {
	return "", errNoWebView
}
