// Command fctl validates and runs factories written to the Open Factory Spec.
package main

import "os"

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
