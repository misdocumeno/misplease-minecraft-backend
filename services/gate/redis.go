package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Redis is a tiny RESP2 client: the gate only needs GET and SET (NX EX).
// Dialing per command keeps state simple and avoids an idle connection pool.
type Redis struct {
	addr     string
	username string
	password string
	db       int
	timeout  time.Duration
}

func ParseRedisURL(raw string, timeout time.Duration) (*Redis, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "redis" && u.Scheme != "rediss" {
		return nil, fmt.Errorf("unsupported redis scheme %q", u.Scheme)
	}
	if u.Scheme == "rediss" {
		return nil, errors.New("rediss is not supported")
	}
	host := u.Host
	if !strings.Contains(host, ":") {
		host = net.JoinHostPort(host, "6379")
	} else {
		h, p, err := net.SplitHostPort(host)
		if err != nil {
			return nil, err
		}
		if p == "" {
			host = net.JoinHostPort(h, "6379")
		}
	}
	db := 0
	if path := strings.TrimPrefix(u.Path, "/"); path != "" {
		n, err := strconv.Atoi(path)
		if err != nil {
			return nil, fmt.Errorf("invalid redis db %q", path)
		}
		db = n
	}
	r := &Redis{addr: host, db: db, timeout: timeout}
	if u.User != nil {
		r.username = u.User.Username()
		if p, ok := u.User.Password(); ok {
			r.password = p
		}
	}
	return r, nil
}

func (r *Redis) do(ctx context.Context, args ...string) (any, error) {
	timeout := r.timeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	if deadline, ok := ctx.Deadline(); ok {
		if until := time.Until(deadline); until < timeout {
			timeout = until
		}
	}
	if timeout <= 0 {
		return nil, context.DeadlineExceeded
	}
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp", r.addr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	br := bufio.NewReader(conn)
	if r.password != "" {
		var auth []string
		if r.username != "" && r.username != "default" {
			auth = []string{"AUTH", r.username, r.password}
		} else {
			auth = []string{"AUTH", r.password}
		}
		if _, err := writeCommand(conn, auth...); err != nil {
			return nil, err
		}
		if _, err := readReply(br); err != nil {
			return nil, fmt.Errorf("redis auth: %w", err)
		}
	}
	if r.db != 0 {
		if _, err := writeCommand(conn, "SELECT", strconv.Itoa(r.db)); err != nil {
			return nil, err
		}
		if _, err := readReply(br); err != nil {
			return nil, err
		}
	}
	if _, err := writeCommand(conn, args...); err != nil {
		return nil, err
	}
	return readReply(br)
}

func writeCommand(w interface{ Write([]byte) (int, error) }, args ...string) (int, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "*%d\r\n", len(args))
	for _, arg := range args {
		fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(arg), arg)
	}
	n, err := w.Write([]byte(b.String()))
	return n, err
}

func readReply(br *bufio.Reader) (any, error) {
	line, err := br.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	if line == "" {
		return nil, errors.New("empty redis reply")
	}
	switch line[0] {
	case '+':
		return line[1:], nil
	case '-':
		return nil, errors.New(line[1:])
	case ':':
		return strconv.ParseInt(line[1:], 10, 64)
	case '$':
		n, err := strconv.Atoi(line[1:])
		if err != nil {
			return nil, err
		}
		if n == -1 {
			return nil, nil
		}
		if n < 0 || n > 64<<20 {
			return nil, fmt.Errorf("invalid bulk length %d", n)
		}
		buf := make([]byte, n+2)
		if _, err := readFull(br, buf); err != nil {
			return nil, err
		}
		return string(buf[:n]), nil
	case '*':
		n, err := strconv.Atoi(line[1:])
		if err != nil {
			return nil, err
		}
		if n == -1 {
			return nil, nil
		}
		out := make([]any, 0, n)
		for i := 0; i < n; i++ {
			v, err := readReply(br)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("unexpected redis reply %q", line)
	}
}

func readFull(br *bufio.Reader, buf []byte) (int, error) {
	read := 0
	for read < len(buf) {
		n, err := br.Read(buf[read:])
		read += n
		if err != nil {
			if read == len(buf) {
				return read, nil
			}
			return read, err
		}
	}
	return read, nil
}

func (r *Redis) GetString(ctx context.Context, key string) (string, bool, error) {
	v, err := r.do(ctx, "GET", key)
	if err != nil {
		return "", false, err
	}
	if v == nil {
		return "", false, nil
	}
	s, ok := v.(string)
	if !ok {
		return "", false, fmt.Errorf("redis GET %s: unexpected reply %T", key, v)
	}
	return s, true, nil
}

func (r *Redis) Set(ctx context.Context, key, value string) error {
	_, err := r.do(ctx, "SET", key, value)
	return err
}

// SetNXEX sets key only if missing. It returns false without an error when the
// key already exists (another login or the agent already asked for this wake).
func (r *Redis) SetNXEX(ctx context.Context, key, value string, seconds int) (bool, error) {
	v, err := r.do(ctx, "SET", key, value, "NX", "EX", strconv.Itoa(seconds))
	if err != nil {
		return false, err
	}
	return v == "OK", nil
}
