package main

import "github.com/tidwall/redcon"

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
