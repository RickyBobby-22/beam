//go:build !windows

package main

import "fmt"

func main() {
	fmt.Println("BeamSetup is a Windows GUI installer (build with GOOS=windows GOARCH=amd64).")
}
