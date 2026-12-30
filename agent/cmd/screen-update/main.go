package main

import (
	"example.edu/canteen-agent/internal/updates"
	"flag"
	"fmt"
	"log"
)

func main() {
	capabilities := flag.Bool("capabilities", false, "print supported signed update profiles without changing state")
	r := flag.Bool("recover", false, "recover interrupted transaction")
	c := flag.Bool("check", false, "check only; skip unconfigured gateway")
	recoverAgent := flag.Bool("recover-agent", false, "recover interrupted Agent replacement")
	flag.Parse()
	if *recoverAgent {
		if err := updates.RecoverAgent(); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *capabilities {
		fmt.Println(`{"localAgentUpdates":true,"managedUpdates":true,"configurationUpdates":true,"keyRotation":true,"sameVersion":false}`)
		return
	}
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
