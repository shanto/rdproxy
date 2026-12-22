package main

import (
	"bufio"
	"bytes"
	"io"
	"strconv"
)

// respValue is a decoded RESP2 reply, used by command translators.
type respValue struct {
	typ     byte
	str     []byte
	integer int64
	array   []respValue
	null    bool
}

// readRespValue reads one complete RESP2 reply from br.
func readRespValue(br *bufio.Reader) (respValue, error) {
	line, err := readRespLine(br)
	if err != nil {
		return respValue{}, err
	}
	if len(line) < 1 {
		return respValue{}, readerError("empty response line")
	}
	v := respValue{typ: line[0]}
	switch line[0] {
	case '+', '-':
		v.str = line[1:]
		return v, nil
	case ':':
		n, err := strconv.ParseInt(string(line[1:]), 10, 64)
		if err != nil {
			return respValue{}, readerError("invalid integer")
		}
		v.integer = n
		return v, nil
	case '$':
		n, err := parseLen(line[1:])
		if err != nil {
			return respValue{}, err
		}
		if n < 0 {
			v.null = true
			return v, nil
		}
		p := make([]byte, n+2)
		if _, err := io.ReadFull(br, p); err != nil {
			return respValue{}, err
		}
		v.str = p[:n]
		return v, nil
	case '*':
		n, err := parseLen(line[1:])
		if err != nil {
			return respValue{}, err
		}
		if n < 0 {
			v.null = true
			return v, nil
		}
		v.array = make([]respValue, n)
		for i := range n {
			elem, err := readRespValue(br)
			if err != nil {
				return respValue{}, err
			}
			v.array[i] = elem
		}
		return v, nil
	}
	return respValue{}, readerError("unexpected response line")
}

func readRespLine(br *bufio.Reader) ([]byte, error) {
	p, err := br.ReadSlice('\n')
	if err == bufio.ErrBufferFull {
		buf := append([]byte{}, p...)
		for err == bufio.ErrBufferFull {
			p, err = br.ReadSlice('\n')
			buf = append(buf, p...)
		}
		p = buf
	}
	if err != nil {
		return nil, err
	}
	if len(p) < 2 || p[len(p)-2] != '\r' {
		return nil, readerError("bad response line terminator")
	}
	return bytes.TrimSuffix(p, []byte("\r\n")), nil
}
