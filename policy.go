package main

import "strings"

// Policy declares how the proxy handles a command that is not prefixed by
// modSingleCommand.
type Policy int

const (
	// PolicyPrefix rewrites keys with the tenant prefix (namespacedCommands).
	PolicyPrefix Policy = iota
	// PolicyPass forwards the command to upstream unmodified.
	PolicyPass
	// PolicyEmulate translates the command into tenant-scoped upstream commands.
	PolicyEmulate
	// PolicyDeny rejects the command without touching upstream.
	PolicyDeny
)

// Non-key commands that are safe to forward unmodified.
var passCommands = map[string]bool{
	"PING":      true,
	"ECHO":      true,
	"QUIT":      true,
	"COMMAND":   true,
	"TIME":      true,
	"ROLE":      true,
	"READONLY":  true,
	"READWRITE": true,
	"ASKING":    true,
	"SELECT":    true,
	"MULTI":     true,
	"EXEC":      true,
	"DISCARD":   true,
	"UNWATCH":   true,
	"HELLO":     true,
}

// Client subcommands that only affect the current connection.
var allowedClientSubcommands = map[string]bool{
	"SETNAME": true,
	"GETNAME": true,
	"SETINFO": true,
	"ID":      true,
	"INFO":    true,
}

// Commands that have a dedicated translator in emulate.go.
var emulatedCommands = map[string]emulateFunc{
	"FLUSHALL":  emulateFlush,
	"FLUSHDB":   emulateFlush,
	"DBSIZE":    emulateDBSize,
	"RANDOMKEY": emulateRandomKey,
	"PUBSUB":    emulatePubSub,
}

// commandPolicy classifies an incoming command. Unknown commands are denied.
func commandPolicy(command string, args [][]byte) Policy {
	switch command {
	case "EVAL", "EVALSHA", "EVAL_RO", "EVALSHA_RO", "FCALL", "FCALL_RO", "SCRIPT", "FUNCTION":
		return PolicyDeny
	case "MEMORY":
		if len(args) > 1 && strings.ToUpper(string(args[1])) == "USAGE" {
			return PolicyPrefix
		}
		return PolicyDeny
	case "CLIENT":
		if len(args) > 1 && allowedClientSubcommands[strings.ToUpper(string(args[1]))] {
			return PolicyPass
		}
		return PolicyDeny
	case "HELLO":
		if len(args) > 1 && string(args[1]) == "3" {
			return PolicyDeny
		}
		return PolicyPass
	}

	if _, ok := namespacedCommands[command]; ok {
		return PolicyPrefix
	}
	if _, ok := emulatedCommands[command]; ok {
		return PolicyEmulate
	}
	if passCommands[command] {
		return PolicyPass
	}
	return PolicyDeny
}
