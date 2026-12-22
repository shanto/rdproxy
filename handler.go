package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"log"
	"net"
	"os/exec"
	"os/user"
	"strconv"
	"strings"

	"github.com/tidwall/redcon"
	"golang.org/x/sys/unix"
)

type Handler struct {
	config  Config
	netMode string
}

type HandlerContext struct {
	upstreamConn   net.Conn
	upstreamReader *bufio.Reader
	username       string
	detached       bool
	inMulti        bool
}

func NewHandler(config Config) *Handler {
	netMode := "tcp"
	if strings.HasPrefix(config.UpstreamRedis, "/") || strings.HasPrefix(config.UpstreamRedis, "@") {
		netMode = "unix"
	}
	return &Handler{
		config:  config,
		netMode: netMode,
	}
}

func (m *Handler) ServeRESP(conn redcon.Conn, cmd redcon.Command) {
	context, ok := conn.Context().(HandlerContext)
	if !ok || context.upstreamConn == nil || context.upstreamReader == nil {
		conn.Close()
		return
	}

	command := strings.ToUpper(string(cmd.Args[0]))
	policy := commandPolicy(command, cmd.Args)

	switch policy {
	case PolicyDeny:
		conn.WriteError("NOPERM command '" + command + "' is not allowed")
		return
	case PolicyEmulate:
		if context.inMulti {
			conn.WriteError("ERR command '" + command + "' is not allowed inside MULTI")
			return
		}
		if err := emulatedCommands[command](&context, conn, cmd.Args); err != nil {
			var ue *upstreamError
			if errors.As(err, &ue) {
				conn.WriteError(ue.msg)
				return
			}
			log.Printf("Failed to execute emulated command %s: %v", command, err)
			conn.Close()
			return
		}
		conn.SetContext(context)
		return
	}

	if policy == PolicyPrefix {
		var reviver reviverFn
		cmd.Args, reviver = modSingleCommand(command, context.username, cmd.Args)

		// Construct RESP command & send to redis
		request := buildRESPCommand(cmd.Args)
		_, err := context.upstreamConn.Write(request)
		if err != nil {
			log.Printf("Failed to send command: %v", err)
			conn.Close()
			return
		}

		// Read response from Redis
		var b bytes.Buffer
		reader := newRespReader(context.upstreamReader, &b, reviver)
		if err = reader.ReadReply(); err != nil {
			log.Printf("Failed to read response: %v", err)
			conn.Close()
			return
		}

		m.finishResponse(conn, &context, command, cmd.Args, b.Bytes())
		return
	}

	// PolicyPass
	request := buildRESPCommand(cmd.Args)
	if _, err := context.upstreamConn.Write(request); err != nil {
		log.Printf("Failed to send command: %v", err)
		conn.Close()
		return
	}

	var b bytes.Buffer
	reader := newRespReader(context.upstreamReader, &b, nil)
	if err := reader.ReadReply(); err != nil {
		log.Printf("Failed to read response: %v", err)
		conn.Close()
		return
	}

	m.finishResponse(conn, &context, command, cmd.Args, b.Bytes())
}

func (m *Handler) finishResponse(conn redcon.Conn, context *HandlerContext, command string, args [][]byte, response []byte) {
	success := len(response) > 0 && response[0] != '-'

	if command == "EXEC" || command == "DISCARD" {
		context.inMulti = false
		conn.SetContext(*context)
	}

	if success {
		switch command {
		case "AUTH":
			if len(args) == 3 {
				context.username = string(args[1])
				log.Printf("Setting username from AUTH: %s", context.username)
				conn.SetContext(*context)
			}
		case "MULTI":
			context.inMulti = true
			conn.SetContext(*context)
		}
	}

	// Send response back to client
	conn.WriteRaw(response)

	if success && (command == "SUBSCRIBE" || command == "PSUBSCRIBE") {
		// this will detach connection from this loop
		context.detached = true
		conn.SetContext(*context)
		dconn := conn.Detach()
		go m.subscriptionLoop(dconn, context.upstreamConn)
	}
}

func detectSocketUsername(nc net.Conn) (string, error) {
	uc, ok := nc.(*net.UnixConn)
	if !ok {
		return "default", nil
	}

	raw, err := uc.SyscallConn()
	if err != nil {
		return "default", fmt.Errorf("syscall conn: %w", err)
	}

	var uid uint32
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		ucred, err := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		if err != nil {
			credErr = err
			return
		}
		uid = ucred.Uid
	}); err != nil {
		return "default", fmt.Errorf("control: %w", err)
	}
	if credErr != nil {
		return "default", fmt.Errorf("SO_PEERCRED: %w", credErr)
	}

	username, err := lookupUsername(uid)
	if err != nil {
		return "default", fmt.Errorf("uid %d: %w", uid, err)
	}
	return username, nil
}

func lookupUsername(uid uint32) (string, error) {
	id := strconv.FormatUint(uint64(uid), 10)
	usr, err := user.LookupId(id)
	if err == nil {
		return usr.Username, nil
	}
	lookupErr := err

	// Static (CGO_ENABLED=0) builds parse /etc/passwd directly and ignore NSS.
	// Fall back to getent, which uses the system NSS configuration.
	if path, pathErr := exec.LookPath("getent"); pathErr == nil {
		out, cmdErr := exec.Command(path, "passwd", id).Output()
		if cmdErr == nil {
			name, _, _ := strings.Cut(strings.TrimSpace(string(out)), ":")
			if name != "" {
				return name, nil
			}
		}
	}
	return "", lookupErr
}

func (m *Handler) AcceptConn(conn redcon.Conn) bool {
	redisConn, err := net.Dial(m.netMode, m.config.UpstreamRedis)
	if err != nil {
		log.Printf("Failed to connect to Redis: %v", err)
		return false
	}

	// Get username from socket (if applies)
	username, err := detectSocketUsername(conn.NetConn())
	if err != nil {
		log.Printf("Failed to detect username from socket: %v", err)
	}

	conn.SetContext(HandlerContext{
		upstreamConn:   redisConn,
		upstreamReader: bufio.NewReader(redisConn),
		username:       username,
	})
	return true
}

func (m *Handler) ClosedConn(conn redcon.Conn, err error) {
	context, ok := conn.Context().(HandlerContext)
	if ok && context.upstreamConn != nil && !context.detached {
		context.upstreamConn.Close()
		context.upstreamConn = nil
	}
}

func (m *Handler) subscriptionLoop(conn redcon.DetachedConn, upConn net.Conn) {
	defer conn.Close()
	defer upConn.Close()
	context, ok := conn.Context().(HandlerContext)
	if !ok || context.upstreamConn == nil {
		conn.Close()
		return
	}

	go (func() {
		for {
			cmd, err := conn.ReadCommand()
			if err != nil {
				log.Printf("Failed to read command: %v", err)
				conn.Close()
				return
			}
			command := strings.ToUpper(string(cmd.Args[0]))
			newArgs, _ := modSingleCommand(command, context.username, cmd.Args)
			cmd.Args = newArgs

			// Construct RESP command & send to redis
			request := buildRESPCommand(cmd.Args)
			_, err = upConn.Write(request)
			if err != nil {
				log.Printf("Failed to send command: %v", err)
				conn.Close()
				return
			}
		}
	})()

	br := bufio.NewReader(upConn)
	for {
		conn.Flush()

		var b bytes.Buffer
		reader := newRespReader(br, &b, nil)
		if err := reader.ReadReply(); err != nil {
			log.Printf("Error reading subscription response: %v", err)
			conn.Close()
			return
		}

		conn.WriteRaw(b.Bytes())
	}
}
