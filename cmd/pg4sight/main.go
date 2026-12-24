// Command pg4sight starts the planner and opens it in the browser.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/tcw/pgPlan/internal/design"
	"github.com/tcw/pgPlan/internal/planner"
	"github.com/tcw/pgPlan/internal/web"
)

// name is what the program calls itself. This is the only place to change it.
const name = "pg4sight"

func main() {
	port := flag.Int("port", 7432, "the local port to use")
	quiet := flag.Bool("no-browser", false, "do not open the browser")
	binaries := flag.String("postgres", "", "the folder of a Postgres 18 installation to use instead of downloading one")
	server := flag.String("server", "", "the address of a Postgres 18 to plan with, instead of starting one. It must be for this program alone")
	listen := flag.String("listen", "localhost", "the address to listen on")
	local := flag.String("localhost", "localhost", "where to find databases on this computer, when running in a container")
	verbose := flag.Bool("verbose", false, "show the messages of the local Postgres")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, options{*port, *quiet, *binaries, *server, *listen, *local, *verbose}); err != nil {
		fmt.Fprintln(os.Stderr, name+":", err)
		os.Exit(1)
	}
}

type options struct {
	port     int
	quiet    bool
	binaries string
	server   string
	listen   string
	local    string
	verbose  bool
}

func run(ctx context.Context, o options) error {
	if o.server == "" && os.Geteuid() == 0 {
		return errors.New("Postgres can't run as root. Start this as an ordinary user")
	}
	// Take the port first, so that a second copy stops before starting Postgres.
	listener, err := net.Listen("tcp", net.JoinHostPort(o.listen, strconv.Itoa(o.port)))
	if err != nil {
		return fmt.Errorf("port %d can't be used. Choose another with -port: %w", o.port, err)
	}
	defer listener.Close()

	sandbox, err := startSandbox(ctx, o)
	if err != nil {
		return err
	}
	defer func() {
		if err := sandbox.Close(); err != nil {
			log.Printf("leave the local Postgres: %v", err)
		}
	}()
	handler, err := web.New(name, o.local, sandbox, design.NewService(sandbox))
	if err != nil {
		return err
	}

	server := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(listener) }()
	address := fmt.Sprintf("http://localhost:%d", o.port)
	fmt.Printf("%s is ready at %s. Press Ctrl+C to stop.\n", name, address)
	if !o.quiet {
		openBrowser(address)
	}
	select {
	case err := <-stopped:
		return err
	case <-ctx.Done():
	}
	end, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := server.Shutdown(end); err != nil {
		server.Close()
	}
	return nil
}

func startSandbox(ctx context.Context, o options) (*planner.Sandbox, error) {
	if o.server != "" {
		return planner.Connect(ctx, o.server)
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return nil, fmt.Errorf("find the cache folder: %w", err)
	}
	messages := io.Discard
	if o.verbose {
		messages = os.Stderr
	}
	fmt.Println("Starting a local Postgres. The first time, it is downloaded.")
	return planner.Start(ctx, planner.Config{CacheDir: filepath.Join(cache, "pg4sight"), Binaries: o.binaries, Log: messages})
}

func openBrowser(address string) {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		c = exec.Command("open", address)
	case "windows":
		c = exec.Command("rundll32", "url.dll,FileProtocolHandler", address)
	default:
		c = exec.Command("xdg-open", address)
	}
	if err := c.Start(); err == nil {
		go c.Wait()
	}
}
