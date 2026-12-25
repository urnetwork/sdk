package fake

import (
	"bufio"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The checks a client of the egress makes (AGENT-24 step 1), shared by the
// unit tests and the conformance runner.

func proxyAuthLine(password string) string {
	if password == "" {
		return ""
	}
	return "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("agent:"+password)) + "\r\n"
}

func readResponse(r *bufio.Reader) (int, string, error) {
	res, err := http.ReadResponse(r, nil)
	if err != nil {
		return 0, "", err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	return res.StatusCode, string(body), err
}

// HTTPGet sends an absolute-form GET through the local HTTP proxy.
func HTTPGet(proxyAddr string, password string, originAddr string, path string) (int, string, error) {
	conn, err := net.DialTimeout("tcp", proxyAddr, 10*time.Second)
	if err != nil {
		return 0, "", err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(30 * time.Second))
	fmt.Fprintf(conn, "GET http://%s%s HTTP/1.1\r\nHost: %s\r\n%sConnection: close\r\n\r\n", originAddr, path, originAddr, proxyAuthLine(password))
	return readResponse(bufio.NewReader(conn))
}

// HTTPConnect opens a CONNECT tunnel through the local HTTP proxy and sends a
// GET inside it.
func HTTPConnect(proxyAddr string, password string, originAddr string, path string) (int, string, error) {
	conn, err := net.DialTimeout("tcp", proxyAddr, 10*time.Second)
	if err != nil {
		return 0, "", err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(30 * time.Second))
	fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n%s\r\n", originAddr, originAddr, proxyAuthLine(password))
	r := bufio.NewReader(conn)
	res, err := http.ReadResponse(r, &http.Request{Method: http.MethodConnect})
	if err != nil {
		return 0, "", err
	}
	if res.StatusCode != http.StatusOK {
		return res.StatusCode, "", nil
	}
	fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", path, originAddr)
	return readResponse(r)
}

// SOCKS5Get connects through the local SOCKS5 proxy, by host name when host
// is not an IP, and sends a GET.
func SOCKS5Get(proxyAddr string, password string, originAddr string, path string) (string, error) {
	host, portText, err := net.SplitHostPort(originAddr)
	if err != nil {
		return "", err
	}
	port, _ := strconv.Atoi(portText)
	conn, err := net.DialTimeout("tcp", proxyAddr, 10*time.Second)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(30 * time.Second))
	r := bufio.NewReader(conn)
	method := byte(0x00)
	if password != "" {
		method = 0x02
	}
	conn.Write([]byte{5, 1, method})
	var choice [2]byte
	if _, err := io.ReadFull(r, choice[:]); err != nil {
		return "", err
	}
	if choice[1] != method {
		return "", fmt.Errorf("socks5: method refused (0x%02x)", choice[1])
	}
	if password != "" {
		user := "agent"
		msg := []byte{1, byte(len(user))}
		msg = append(msg, user...)
		msg = append(msg, byte(len(password)))
		msg = append(msg, password...)
		conn.Write(msg)
		var status [2]byte
		if _, err := io.ReadFull(r, status[:]); err != nil {
			return "", err
		}
		if status[1] != 0 {
			return "", errors.New("socks5: password refused")
		}
	}
	req := []byte{5, 1, 0}
	if ip := net.ParseIP(host); ip != nil && ip.To4() != nil {
		req = append(req, 1)
		req = append(req, ip.To4()...)
	} else {
		req = append(req, 3, byte(len(host)))
		req = append(req, host...)
	}
	req = binary.BigEndian.AppendUint16(req, uint16(port))
	conn.Write(req)
	var reply [10]byte
	if _, err := io.ReadFull(r, reply[:]); err != nil {
		return "", err
	}
	if reply[1] != 0 {
		return "", fmt.Errorf("socks5: connect refused (0x%02x)", reply[1])
	}
	fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", path, originAddr)
	_, body, err := readResponse(r)
	return body, err
}

// SOCKS5NoAuthRefused reports whether the proxy refuses a client offering no
// authentication, as it must while a password is set.
func SOCKS5NoAuthRefused(proxyAddr string) (bool, error) {
	conn, err := net.DialTimeout("tcp", proxyAddr, 10*time.Second)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	conn.Write([]byte{5, 1, 0})
	var choice [2]byte
	if _, err := io.ReadFull(conn, choice[:]); err != nil {
		return false, err
	}
	return choice[1] == 0xff, nil
}

// WaitListening waits until addr accepts a connection.
func WaitListening(addr string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			conn.Close()
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s did not open: %w", addr, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// Contains is strings.Contains, for the checks' messages.
func Contains(s string, sub string) bool { return strings.Contains(s, sub) }
