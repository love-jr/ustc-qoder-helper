//go:build !linux

package main

func syncDir(string) error  { return nil }
func initData(string) error { return nil }
