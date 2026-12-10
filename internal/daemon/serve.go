package daemon

import (
	"context"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	failed "github.com/ghokun/coyote/error"
	"github.com/ghokun/coyote/internal/ipc"
	"github.com/ghokun/coyote/internal/mock"
	"github.com/ghokun/coyote/internal/paths"
)

// Options configures Serve.
type Options struct {
	Version string
	// APIAddr enables the opt-in TCP listener (e.g. 127.0.0.1:24124). Empty
	// means the daemon only listens on its unix socket.
	APIAddr string
	// AllowRemote permits a non-loopback APIAddr.
	AllowRemote bool
	// AllowPublish permits scenarios whose rules publish to a broker.
	AllowPublish bool
}

func newServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

// Serve runs the daemon in the current process: it opens the supervisor,
// binds the unix socket (and the TCP listener when enabled), serves the
// /v1 API, and blocks until SIGINT/SIGTERM or POST /v1/shutdown. It cleans
// up the socket and pidfile on exit.
func Serve(opts Options) error {
	var apiHost, apiPort string
	if opts.APIAddr != "" {
		var err error
		if apiHost, apiPort, err = ipc.ParseAPIAddr(opts.APIAddr, opts.AllowRemote); err != nil {
			return failed.Because(err.Error(), nil)
		}
	}
	if err := paths.EnsureConfigDir(); err != nil {
		return failed.Because("failed to create config dir:", err)
	}
	// Drop a stale socket from a crashed daemon.
	if _, err := os.Stat(paths.SocketPath()); err == nil {
		_ = os.Remove(paths.SocketPath())
	}
	sup, err := Open()
	if err != nil {
		return err
	}
	defer func() { _ = sup.Close() }()

	scenarios := mock.NewManager(mock.Options{AllowPublish: opts.AllowPublish})
	defer scenarios.Close()

	shutdownOnce := make(chan struct{}, 1)
	handler := ipc.NewHandler(sup, ipc.Config{
		Version:    opts.Version,
		SocketPath: paths.SocketPath(),
		APIAddr:    opts.APIAddr,

		Scenarios:    scenarios,
		AllowPublish: opts.AllowPublish,
		StartedAt:    time.Now().UTC(),
		OnShutdown: func() {
			select {
			case shutdownOnce <- struct{}{}:
			default:
			}
		},
	})
	srv := newServer(handler)

	ln, err := net.Listen("unix", paths.SocketPath())
	if err != nil {
		return failed.Because("failed to bind daemon socket:", err)
	}
	_ = os.Chmod(paths.SocketPath(), 0o600)

	// Optional TCP listener: Host check, then bearer token, then the same
	// handler as the socket.
	var tcpSrv *http.Server
	var tcpLn net.Listener
	if opts.APIAddr != "" {
		token, err := ipc.NewToken()
		if err != nil {
			_ = ln.Close()
			return failed.Because("failed to generate API token:", err)
		}
		if err := paths.WriteToken(token); err != nil {
			_ = ln.Close()
			return failed.Because("failed to write API token:", err)
		}
		h := ipc.RequireBearer(token, handler)
		switch {
		case ipc.IsLoopbackHost(apiHost):
			h = ipc.RequireHost(ipc.LoopbackHosts(apiPort), h)
		case apiHost != "" && apiHost != "0.0.0.0" && apiHost != "::":
			log.Printf("WARNING: API listener is reachable beyond this machine (%s)", opts.APIAddr)
			h = ipc.RequireHost(append(ipc.LoopbackHosts(apiPort), opts.APIAddr), h)
		default:
			// Wildcard bind: we cannot know which Host values clients use.
			log.Printf("WARNING: API listener binds all interfaces (%s); only the bearer token protects it", opts.APIAddr)
		}
		tcpLn, err = net.Listen("tcp", opts.APIAddr)
		if err != nil {
			_ = ln.Close()
			_ = os.Remove(paths.TokenPath())
			return failed.Because("failed to bind API address:", err)
		}
		tcpSrv = newServer(h)
	}

	if err := os.WriteFile(paths.PidPath(), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		_ = ln.Close()
		if tcpLn != nil {
			_ = tcpLn.Close()
		}
		return failed.Because("failed to write pidfile:", err)
	}
	cleanup := func() {
		_ = ln.Close()
		if tcpLn != nil {
			_ = tcpLn.Close()
			_ = os.Remove(paths.TokenPath())
		}
		_ = os.Remove(paths.SocketPath())
		_ = os.Remove(paths.PidPath())
	}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	serveErr := make(chan error, 2)
	go func() {
		log.Printf("coyote daemon listening on %s", paths.SocketPath())
		serveErr <- srv.Serve(ln)
	}()
	if tcpSrv != nil {
		go func() {
			log.Printf("coyote API listening on %s (token in %s)", opts.APIAddr, paths.TokenPath())
			serveErr <- tcpSrv.Serve(tcpLn)
		}()
	}

	select {
	case sig := <-sigCh:
		log.Printf("received %s, shutting down...", sig)
	case <-shutdownOnce:
		log.Printf("shutdown requested via API")
	case err := <-serveErr:
		cleanup()
		if err != nil && err != http.ErrServerClosed {
			return failed.Because("daemon serve error:", err)
		}
		return nil
	}
	// Graceful drain: stop accepting, then stop tasks.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	if tcpSrv != nil {
		_ = tcpSrv.Shutdown(ctx)
	}
	sup.ShutdownAll()
	cleanup()
	return nil
}
