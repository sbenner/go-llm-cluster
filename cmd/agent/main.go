package main

import (
	"flag"
	"log"
	"os"
	"time"

	"go-llm-cluster/internal/agent"
)

func main() {
	started := time.Now()
	cfg, err := agent.NewConfig(flag.CommandLine, os.Args[1:])
	if err != nil {
		log.Fatal(err)
	}
	log.SetFlags(log.LstdFlags | log.Lmicroseconds | log.LUTC)
	server, err := agent.NewAgentServer(cfg, started)
	if err != nil {
		log.Fatal(err)
	}
	log.Fatal(server.ListenAndServe())
}
