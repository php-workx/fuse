package webui

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"github.com/php-workx/fuse/internal/monitor"
)

// Options has no bind-address override. The CLI supplies an interactive terminal.
type Options struct {
	Port     int
	ReadOnly bool
	NoOpen   bool
	Input    io.Reader
	Output   io.Writer
	Reader   *monitor.Reader
}

// Run serves the foreground, read-only console on an IPv4 loopback listener.
func Run(ctx context.Context, opts Options) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if opts.Port < 0 || opts.Port > 65535 || !opts.ReadOnly || opts.Reader == nil || opts.Input == nil || opts.Output == nil {
		return errors.New("invalid read-only console options")
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", hostForPort(opts.Port))
	if err != nil {
		return fmt.Errorf("listen on local console: %w", err)
	}
	bounded := newLimitedListener(listener, 32)
	defer bounded.Close()
	handler, err := NewHandler(listener.Addr().String(), opts.Reader)
	if err != nil {
		return err
	}
	defer handler.Close()
	server := &http.Server{
		Handler: handler, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second,
		MaxHeaderBytes: 8192,
		BaseContext:    func(net.Listener) context.Context { return ctx }, ErrorLog: log.New(io.Discard, "", 0),
	}
	url := "http://" + listener.Addr().String()
	if _, err = fmt.Fprintln(opts.Output, "Fuse console: "+url); err != nil {
		return err
	}
	if pairErr := printPairing(handler, opts.Output); pairErr != nil {
		return pairErr
	}
	served := make(chan error, 1)
	go func() { served <- server.Serve(bounded) }()
	if !opts.NoOpen {
		if err = launchLocalBrowser(url); err != nil {
			_, _ = fmt.Fprintln(opts.Output, "Browser could not be opened; open the local URL above manually.")
		}
	}
	rotated := make(chan error, 1)
	go func() { rotated <- rotatePairing(ctx, opts.Input, opts.Output, handler) }()
	select {
	case <-ctx.Done():
		return shutDownServer(server, handler)
	case err = <-rotated:
		if shutdownErr := shutDownServer(server, handler); shutdownErr != nil {
			return shutdownErr
		}
		if errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	case err = <-served:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func printPairing(h *Handler, out io.Writer) error {
	code, err := h.auth.issuePairing()
	if err != nil {
		return err
	}
	if _, err = fmt.Fprintln(out, "Pairing code: "+code); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, "Code expires in 2 minutes and can be used once. Press Enter for a fresh code.")
	return err
}

// Terminal EOF exits the foreground server; local operator input alone rotates codes.
func rotatePairing(ctx context.Context, input io.Reader, out io.Writer, h *Handler) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 128), 1024)
	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := printPairing(h, out); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func shutDownServer(server *http.Server, h *Handler) error {
	h.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		_ = server.Close()
		return err
	}
	return nil
}

// The URL is internally constructed from the literal loopback listener. No shell
// interpolation, user-selected executable, token, or remote URL is passed.
func launchLocalBrowser(url string) error {
	var command *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		command = exec.Command("open", url)
	case "linux":
		command = exec.Command("xdg-open", url)
	case "windows":
		command = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url)
	default:
		return errors.New("browser launcher unsupported")
	}
	if err := command.Start(); err != nil {
		return err
	}
	go func() { _ = command.Wait() }()
	return nil
}

type limitedListener struct {
	net.Listener
	slots chan struct{}
	done  chan struct{}
	once  sync.Once
}

func newLimitedListener(listener net.Listener, limit int) *limitedListener {
	return &limitedListener{Listener: listener, slots: make(chan struct{}, limit), done: make(chan struct{})}
}

func (l *limitedListener) Accept() (net.Conn, error) {
	select {
	case l.slots <- struct{}{}:
	case <-l.done:
		return nil, net.ErrClosed
	}
	conn, err := l.Listener.Accept()
	if err != nil {
		<-l.slots
		return nil, err
	}
	return &limitedConn{Conn: conn, release: func() { <-l.slots }}, nil
}

func (l *limitedListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return l.Listener.Close()
}

type limitedConn struct {
	net.Conn
	release func()
	once    sync.Once
}

func (c *limitedConn) Close() error { err := c.Conn.Close(); c.once.Do(c.release); return err }
