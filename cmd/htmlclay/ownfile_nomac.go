//go:build !darwin

package main

func takeNewNameDispatch([]string) (int, bool) { return 0, false }

func openAfterExit(int, bool, bool) (int, bool) { return 0, false }
