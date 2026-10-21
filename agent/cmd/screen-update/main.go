package main

import (
	"example.edu/canteen-agent/internal/updates"
	"flag"
	"log"
)

func main() {
	r := flag.Bool("recover", false, "recover interrupted transaction")
	c := flag.Bool("check", false, "check only; skip unconfigured gateway")
	flag.Parse()
	if *c {
		if e := updates.Check(); e != nil {
			log.Fatal(e)
		}
		return
	}
	if e := updates.Run(*r); e != nil {
		log.Fatal(e)
	}
}
