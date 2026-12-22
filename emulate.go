package main

import (
	"bytes"
	"math/rand"
	"strconv"
	"strings"

	"github.com/tidwall/redcon"
)

// upstreamError is a Redis error reply that should be forwarded to the client
// without closing the upstream connection.
type upstreamError struct {
	msg string
}

func (e *upstreamError) Error() string { return e.msg }

// emulateFunc translates a non-prefix command into tenant-scoped upstream
// commands and writes the corresponding reply to conn.
type emulateFunc func(ctx *HandlerContext, conn redcon.Conn, args [][]byte) error

func (ctx *HandlerContext) upstreamSend(args [][]byte) error {
	_, err := ctx.upstreamConn.Write(buildRESPCommand(args))
	return err
}

// upstreamValue sends a command upstream and decodes its RESP2 reply.
func (ctx *HandlerContext) upstreamValue(args [][]byte) (respValue, error) {
	if err := ctx.upstreamSend(args); err != nil {
		return respValue{}, err
	}
	return readRespValue(ctx.upstreamReader)
}

// relayUpstreamError writes an upstream error reply to the client.
func relayUpstreamError(conn redcon.Conn, v respValue) bool {
	if v.typ == '-' {
		conn.WriteError(string(v.str))
		return true
	}
	return false
}

func checkUpstreamError(v respValue) error {
	if v.typ == '-' {
		return &upstreamError{msg: string(v.str)}
	}
	return nil
}

func tenantPrefix(ctx *HandlerContext) []byte {
	return []byte(ctx.username + ":")
}

// escapeGlob escapes Redis glob metacharacters so the prefix matches literally.
func escapeGlob(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\\', '*', '?', '[', ']':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// scanTenantKeys scans all keys under the current tenant prefix in batches.
func scanTenantKeys(ctx *HandlerContext, count int, batch func(keys [][]byte) error) error {
	prefix := tenantPrefix(ctx)
	pattern := escapeGlob(string(prefix)) + "*"
	cursor := "0"
	for {
		v, err := ctx.upstreamValue([][]byte{
			[]byte("SCAN"), []byte(cursor), []byte("MATCH"), []byte(pattern), []byte("COUNT"), []byte(strconv.Itoa(count)),
		})
		if err != nil {
			return err
		}
		if err := checkUpstreamError(v); err != nil {
			return err
		}
		if v.typ != '*' || len(v.array) != 2 || v.array[1].typ != '*' {
			return readerError("malformed SCAN reply")
		}
		cursor = string(v.array[0].str)
		keys := make([][]byte, 0, len(v.array[1].array))
		for _, e := range v.array[1].array {
			if e.typ == '$' && bytes.HasPrefix(e.str, prefix) {
				keys = append(keys, e.str)
			}
		}
		if len(keys) > 0 {
			if err := batch(keys); err != nil {
				return err
			}
		}
		if cursor == "0" {
			return nil
		}
	}
}

func emulateFlush(ctx *HandlerContext, conn redcon.Conn, args [][]byte) error {
	if len(args) > 2 {
		conn.WriteError("ERR syntax error")
		return nil
	}
	err := scanTenantKeys(ctx, 1000, func(keys [][]byte) error {
		cmd := make([][]byte, 0, len(keys)+1)
		cmd = append(cmd, []byte("UNLINK"))
		cmd = append(cmd, keys...)
		v, err := ctx.upstreamValue(cmd)
		if err != nil {
			return err
		}
		return checkUpstreamError(v)
	})
	if err != nil {
		return err
	}
	conn.WriteString("+OK\r\n")
	return nil
}

func emulateDBSize(ctx *HandlerContext, conn redcon.Conn, args [][]byte) error {
	if len(args) != 1 {
		conn.WriteError("ERR wrong number of arguments for 'dbsize' command")
		return nil
	}
	count := 0
	err := scanTenantKeys(ctx, 1000, func(keys [][]byte) error {
		count += len(keys)
		return nil
	})
	if err != nil {
		return err
	}
	conn.WriteInt64(int64(count))
	return nil
}

func emulateRandomKey(ctx *HandlerContext, conn redcon.Conn, args [][]byte) error {
	if len(args) != 1 {
		conn.WriteError("ERR wrong number of arguments for 'randomkey' command")
		return nil
	}
	prefix := tenantPrefix(ctx)
	var chosen []byte
	seen := 0
	err := scanTenantKeys(ctx, 1000, func(keys [][]byte) error {
		for _, k := range keys {
			seen++
			if rand.Intn(seen) == 0 {
				chosen = append([]byte(nil), k...)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if chosen == nil {
		conn.WriteNull()
		return nil
	}
	conn.WriteBulk(chosen[len(prefix):])
	return nil
}

func emulatePubSub(ctx *HandlerContext, conn redcon.Conn, args [][]byte) error {
	if len(args) < 2 {
		conn.WriteError("ERR wrong number of arguments for 'pubsub' command")
		return nil
	}
	sub := strings.ToUpper(string(args[1]))
	prefix := tenantPrefix(ctx)

	switch sub {
	case "CHANNELS", "SHARDCHANNELS":
		pattern := ""
		if len(args) > 2 {
			pattern = string(args[2])
		}
		match := escapeGlob(string(prefix)) + pattern
		if pattern == "" {
			match += "*"
		}
		v, err := ctx.upstreamValue([][]byte{[]byte("PUBSUB"), []byte(sub), []byte(match)})
		if err != nil {
			return err
		}
		if err := checkUpstreamError(v); err != nil {
			return err
		}
		if v.typ != '*' {
			return readerError("malformed PUBSUB reply")
		}
		out := make([][]byte, 0, len(v.array))
		for _, e := range v.array {
			if e.typ == '$' && bytes.HasPrefix(e.str, prefix) {
				out = append(out, e.str[len(prefix):])
			}
		}
		conn.WriteArray(len(out))
		for _, ch := range out {
			conn.WriteBulk(ch)
		}
		return nil
	case "NUMSUB", "SHARDNUMSUB":
		cmdArgs := make([][]byte, 0, len(args))
		cmdArgs = append(cmdArgs, []byte("PUBSUB"), []byte(sub))
		for _, ch := range args[2:] {
			cmdArgs = append(cmdArgs, append(append([]byte{}, prefix...), ch...))
		}
		v, err := ctx.upstreamValue(cmdArgs)
		if err != nil {
			return err
		}
		if err := checkUpstreamError(v); err != nil {
			return err
		}
		if v.typ != '*' || len(v.array)%2 != 0 {
			return readerError("malformed PUBSUB reply")
		}
		conn.WriteArray(len(v.array))
		for i := 0; i < len(v.array); i += 2 {
			name := v.array[i].str
			if bytes.HasPrefix(name, prefix) {
				name = name[len(prefix):]
			}
			conn.WriteBulk(name)
			conn.WriteInt64(v.array[i+1].integer)
		}
		return nil
	case "NUMPAT":
		conn.WriteError("NOPERM PUBSUB NUMPAT is not supported by rdproxy")
		return nil
	default:
		conn.WriteError("ERR unknown PUBSUB subcommand '" + sub + "'")
		return nil
	}
}
