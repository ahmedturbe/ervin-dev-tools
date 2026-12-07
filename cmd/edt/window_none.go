//go:build !window

package main

// Without -tags window there is no own window: the page opens in Chrome's app mode or the browser.
const nativeWindow = false

func runWindow(string, <-chan struct{}) error { return nil }
