//go:build unix && !linux

package main

func tmpfsAvailable() bool { return false }
