// rac-native-network: a small lobby directory for the R&C native ports. Hosts list their games, players find them.
// Configuration: flags, or the environment variables named in each flag's help (a flag wins).
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	stdlog "log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/RAC-Native/rac-native-network/internal/network"
)

var version = "dev"

const (
	heartbeat = 15 * time.Second
	expiry    = 45 * time.Second
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "rac-native-network:", err)
		os.Exit(1)
	}
}

func run() error {
	env := func(key, def string) string {
		if v, ok := os.LookupEnv(key); ok {
			return v
		}
		return def
	}
	str := func(name, key, def, help string) *string {
		return flag.String(name, env(key, def), help+" ($"+key+")")
	}
	listen := str("listen", "RNN_LISTEN", ":8470", "address to listen on")
	name := str("name", "RNN_NAME", "RAC Native Network", "the network's name, shown to players")
	message := str("message", "RNN_MESSAGE", "", "a line shown to players")
	relay := str("relay", "RNN_RELAY", "", "the relay's public host:port (rac-net-server --relay); empty: none")
	proxies := str("trusted-proxies", "RNN_TRUSTED_PROXIES", "", "proxies whose X-Forwarded-For counts: addresses, prefixes, or \"private\"")
	tlsMode := str("tls", "RNN_TLS", "off", "off (behind an HTTPS proxy), self-signed, or files")
	cert := str("cert", "RNN_TLS_CERT", "", "with -tls files: the certificate chain (PEM), read at the start: restart after renewing it")
	key := str("key", "RNN_TLS_KEY", "", "with -tls files: the private key (PEM)")
	data := str("data", "RNN_DATA", "data", "with -tls self-signed: where the certificate is kept")
	private := flag.Bool("allow-private", env("RNN_ALLOW_PRIVATE", "") == "1", "list hosts with a private address, for a LAN ($RNN_ALLOW_PRIVATE=1)")
	health := flag.Bool("healthcheck", false, "ask the running server whether it is well, and exit")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return nil
	}
	if *health {
		return check(*listen, *tlsMode != "off")
	}
	if *relay != "" {
		if _, _, err := net.SplitHostPort(*relay); err != nil {
			return fmt.Errorf("-relay: %w", err)
		}
	}
	trusted, err := network.ParseProxies(*proxies)
	if err != nil {
		return fmt.Errorf("-trusted-proxies: %w", err)
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	api := network.NewServer(network.Config{
		Name: *name, Message: *message, Version: version, Relay: *relay, Heartbeat: heartbeat,
		TrustedProxies: trusted, AllowPrivate: *private, Log: log,
	}, network.NewStore(2000, 8, expiry))

	srv := &http.Server{
		Addr: *listen, Handler: api.Handler(),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second,
		IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10,
		ErrorLog: stdlog.New(io.Discard, "", 0), // broken connections, with the caller's address: not kept
	}
	switch *tlsMode {
	case "off":
	case "self-signed":
		c, err := network.SelfSigned(*data)
		if err != nil {
			return err
		}
		pin, err := network.Pin(c)
		if err != nil {
			return err
		}
		srv.TLSConfig = &tls.Config{Certificates: []tls.Certificate{c}, MinVersion: tls.VersionTLS12}
		_, port, _ := net.SplitHostPort(*listen)
		log.Info("self-signed certificate: give players this address", "address", "https://YOUR-HOST:"+port+"#sha256="+pin)
	case "files":
		c, err := tls.LoadX509KeyPair(*cert, *key)
		if err != nil {
			return err
		}
		srv.TLSConfig = &tls.Config{Certificates: []tls.Certificate{c}, MinVersion: tls.VersionTLS12}
	default:
		return fmt.Errorf("-tls: %q is not off, self-signed or files", *tlsMode)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	failed := make(chan error, 1)
	go func() {
		if srv.TLSConfig != nil {
			failed <- srv.ListenAndServeTLS("", "")
		} else {
			failed <- srv.ListenAndServe()
		}
	}()
	log.Info("listening", "address", *listen, "tls", *tlsMode, "relay", *relay, "version", version)
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	log.Info("stopping")
	end, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(end); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return nil
}

// check is the container's health check: the image has no shell and no curl.
func check(listen string, secure bool) error {
	_, port, err := net.SplitHostPort(listen)
	if err != nil {
		return err
	}
	scheme := "http"
	if secure {
		scheme = "https"
	}
	c := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // itself, on the loopback
	}}
	r, err := c.Get(scheme + "://127.0.0.1:" + port + "/healthz")
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		return errors.New(r.Status)
	}
	return nil
}
