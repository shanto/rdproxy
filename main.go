package main

import (
	"log"
	"strings"

	"github.com/kelseyhightower/envconfig"
	"github.com/tidwall/redcon"
)

func main() {
	var s Config
	err := envconfig.Process("", &s)
	if err != nil {
		log.Fatal(err.Error())
	}

	handler := NewHandler(s)
	netMode := "tcp"

	log.Printf("started server at %s", s.Listen)

	if strings.HasPrefix(s.Listen, "/") {
		netMode = "unix"
	}

	err = redcon.ListenAndServeNetwork(
		netMode, s.Listen,
		handler.ServeRESP,
		handler.AcceptConn,
		handler.ClosedConn,
	)
	if err != nil {
		log.Fatal(err)
	}
}
