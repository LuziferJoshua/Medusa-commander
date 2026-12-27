//go:build !windows

package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) != 6 {
		fmt.Println("Aufruf: vorsetup <Setup-Datei> <Vorname> <Nachname> <Stadt> <Passwort>")
		os.Exit(2)
	}
	a := os.Args
	if _, err := change(a[1], listName, person{a[2], a[3], a[4]}, a[5], a[5]); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
}
