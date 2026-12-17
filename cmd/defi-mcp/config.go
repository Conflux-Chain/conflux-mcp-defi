package main

import (
	"errors"
	"net"
	"os"
	"strconv"

	"github.com/joho/godotenv"
)

func listenAddress() (string, error) {
	const key = "DEFI_MCP_ADDR"
	file, err := godotenv.Read(".env")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		// Parse errors can include file contents.
		return "", errors.New("cannot read or parse .env")
	}
	addr, ok := os.LookupEnv(key)
	if !ok {
		addr, ok = file[key]
		if !ok {
			addr = "127.0.0.1:8080"
		}
	}

	_, port, err := net.SplitHostPort(addr)
	n, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || portErr != nil || n == 0 {
		return "", errors.New(key + " must be a host:port with port 1-65535")
	}
	return addr, nil
}
