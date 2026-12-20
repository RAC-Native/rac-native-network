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
	"strconv"
	"strings"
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
	chatDir := str("chat-dir", "RNN_CHAT_DIR", "", "keep games' chat logs in this folder; empty: none are kept")
	chatKey := str("chat-key", "RNN_CHAT_KEY", "", "with -chat-dir: a game needs this key to open a log; empty: any game may")
	chatDays := flag.Int("chat-days", intEnv("RNN_CHAT_DAYS", 90), "with -chat-dir: delete a log not written to for this many days, 0 never ($RNN_CHAT_DAYS)")
	chatMB := flag.Int("chat-max-mb", intEnv("RNN_CHAT_MAX_MB", 500), "with -chat-dir: all logs together, the oldest deleted first ($RNN_CHAT_MAX_MB)")
	adminToken := str("admin-token", "RNN_ADMIN_TOKEN", "", "the token for /admin/ and /v1/admin/ (32 characters or more); empty: no admin pages")
	adminFile := str("admin-token-file", "RNN_ADMIN_TOKEN_FILE", "", "read -admin-token from this file (a Docker secret)")
	adminAllow := str("admin-allow", "RNN_ADMIN_ALLOW", "", "only these addresses and prefixes reach the admin pages; empty: any, with the token")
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
	var chat *network.ChatStore
	if *chatDir != "" {
		chat, err = network.OpenChatStore(network.ChatConfig{
			Dir: *chatDir, Key: *chatKey, Days: *chatDays, MaxBytes: int64(*chatMB) << 20,
			OnWriteError: func(err error) { log.Error("chat log", "error", err) },
		})
		if err != nil {
			return fmt.Errorf("-chat-dir: %w", err)
		}
	}
	admin := network.ChatAdmin{Token: *adminToken}
	if *adminFile != "" {
		b, err := os.ReadFile(*adminFile)
		if err != nil {
			return fmt.Errorf("-admin-token-file: %w", err)
		}
		admin.Token = strings.TrimSpace(string(b))
	}
	if admin.Token != "" && len(admin.Token) < 32 {
		return errors.New("-admin-token: 32 characters or more (openssl rand -hex 24)")
	}
	if admin.Allow, err = network.ParseProxies(*adminAllow); err != nil {
		return fmt.Errorf("-admin-allow: %w", err)
	}
	api := network.NewServer(network.Config{
		Name: *name, Message: *message, Version: version, Relay: *relay, Heartbeat: heartbeat,
		TrustedProxies: trusted, AllowPrivate: *private, Chat: chat, Admin: admin, Log: log,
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
	log.Info("listening", "address", *listen, "tls", *tlsMode, "relay", *relay, "version", version,
		"chat_logs", chat != nil, "admin", admin.Token != "" && chat != nil)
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

func intEnv(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return v
	}
	return def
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
