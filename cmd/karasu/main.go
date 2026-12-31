// Command karasu serves a private Japanese reader on the local loopback.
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
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"karasu/internal/ai"
	"karasu/internal/anki"
	"karasu/internal/config"
	"karasu/internal/diagnostics"
	"karasu/internal/httpapi"
	"karasu/internal/inbox"
	"karasu/internal/inference"
	"karasu/internal/library"
	"karasu/internal/media"
	"karasu/internal/private"
	"karasu/internal/study"
	"karasu/internal/transport"
)

const version = "0.6.0"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "Karasu:", private.Message(err))
		os.Exit(1)
	}
}

func probeHealth(addr string) error {
	client := http.Client{
		Transport:     &http.Transport{Proxy: nil},
		Timeout:       3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Get("http://" + addr + "/healthz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return private.Problem("服务未就绪。")
	}
	return nil
}

func scrubSecretEnv() {
	os.Unsetenv("KARASU_PASSWORD_FILE")
	os.Unsetenv("KARASU_YOUTUBE_COOKIES_FILE")
	for _, task := range []string{"SPEECH", "OCR"} {
		for _, name := range []string{"API_KEY", "API_KEY_FILE", "URL", "MODEL"} {
			os.Unsetenv("KARASU_" + task + "_" + name)
		}
	}
}

func run() error {
	defaultPort := 8767
	if raw := os.Getenv("KARASU_PORT"); raw != "" {
		defaultPort, _ = strconv.Atoi(raw)
	}
	data := flag.String("data", "", "private directory for library, queue and model settings")
	check := flag.Bool("healthcheck", false, "probe the local server and exit")
	port := flag.Int("port", defaultPort, "local reader port")
	ankiPort := flag.Int("anki-port", 8765, "local AnkiConnect port")
	show := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *show {
		fmt.Println("Karasu", version)
		return nil
	}
	if *port < 1 || *port > 65535 || *ankiPort < 1 || *ankiPort > 65535 {
		return private.Problem("请检查端口号。")
	}
	addr := "127.0.0.1:" + strconv.Itoa(*port)
	if *check {
		return probeHealth(addr)
	}
	if *data == "" {
		if root := os.Getenv("KARASU_DATA"); root != "" {
			*data = root
		} else {
			home, err := os.UserHomeDir()
			if err != nil {
				return private.Problem("未找到用户目录。")
			}
			*data = config.DataDir(home)
		}
	}
	access, err := httpapi.NewAccess(os.Getenv("KARASU_ORIGIN"), os.Getenv("KARASU_PASSWORD_FILE"))
	if err != nil {
		return err
	}
	container := os.Getenv("KARASU_CONTAINER") == "1"
	integrated := os.Getenv("KARASU_INTEGRATED") == "1"
	ankiEnabled := !container && !access.Remote()
	if ankiEnabled && *ankiPort == *port {
		return private.Problem("请检查端口号。")
	}
	*data, err = filepath.Abs(*data)
	if err != nil {
		return err
	}
	if err = private.Directory(*data); err != nil {
		return err
	}
	lock, err := private.Lock(*data)
	if err != nil {
		return err
	}
	defer lock.Close()
	runtime, err := config.Read(*data)
	if err != nil {
		return err
	}
	if path := os.Getenv("KARASU_SSH_CONFIG"); path != "" {
		if !filepath.IsAbs(path) {
			return private.Problem("SSH 配置需要使用绝对路径。")
		}
		if _, err = private.ReadRegular(path, 1<<20, true); err != nil {
			return err
		}
	}
	profiles, err := ai.NewStore(*data, study.Languages, runtime.SSH)
	if err != nil {
		return err
	}
	bind := addr
	if container {
		bind = "0.0.0.0:" + strconv.Itoa(*port)
	}
	listener, err := net.Listen("tcp4", bind)
	if err != nil {
		return private.Problem("无法监听本机端口。请检查 Karasu 是否已经启动。")
	}
	defer listener.Close()
	proxy, err := config.YouTubeProxy()
	if err != nil {
		return err
	}
	ytCookies, err := config.NewYouTubeCookies(*data, os.Getenv("KARASU_YOUTUBE_COOKIES_FILE"))
	if err != nil {
		return err
	}
	logs := diagnostics.New(os.Stderr)
	dirs, err := config.MediaDirs(*data)
	if err != nil {
		return err
	}
	limits, err := config.Resources()
	if err != nil {
		return err
	}
	router, err := inference.FromEnv(limits)
	if err != nil {
		return err
	}
	var processor library.Processor
	if len(runtime.Video) > 0 {
		processor = media.Processor{Workers: runtime.Video, Logs: logs, YouTubeProxy: proxy, YouTubeCookies: ytCookies, Inference: router}
	}
	processing, err := config.NewProcessing(*data, limits)
	if err != nil {
		return err
	}
	// No child (including an optional SSH transport) inherits a provider key or password path.
	scrubSecretEnv()
	lib, err := library.OpenConfigured(dirs.Processed, processor, logs, processing)
	if err != nil {
		return err
	}
	defer lib.Close()
	var client *anki.Client
	var bridge *anki.Bridge
	if ankiEnabled {
		b, err := private.ReadRegular(filepath.Join(*data, "anki.key"), 2050, true)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		client = anki.NewClient(*ankiPort, strings.TrimSpace(string(b)))
		bridge, err = anki.Open(*data, client, lib)
		if err != nil {
			return err
		}
		defer bridge.Close()
	}
	watch, err := inbox.OpenWithLog(dirs.Inbox, lib, logs)
	if err != nil {
		return err
	}
	defer watch.Close()
	analyzer := study.NewAnalyzer(runtime.Morphology, *data)
	defer analyzer.Close()
	handler := httpapi.New(*port, httpapi.Dependencies{
		Processing:   processing,
		Access:       access,
		Library:      lib,
		Inbox:        watch,
		Folders:      dirs,
		Profiles:     profiles,
		Models:       transport.NewClient(runtime.SSH, access.Remote()),
		Logs:           logs,
		Version:        version,
		YouTubeProxy:   proxy != "",
		YouTubeCookies: ytCookies,
		Integrated:     integrated,
		Container:    container,
		Analyzer:     analyzer,
		Anki:         client,
		Bridge:       bridge,
		Workers:      runtime.Video,
	})
	return serve(listener, addr, handler, logs)
}

func serve(listener net.Listener, addr string, handler http.Handler, logs *diagnostics.Log) error {
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	baseCtx, cancelBase := context.WithCancel(context.Background())
	defer cancelBase()
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 8 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          log.New(io.Discard, "", 0),
		BaseContext:       func(net.Listener) context.Context { return baseCtx },
	}
	ended := make(chan error, 1)
	go func() { ended <- srv.Serve(listener) }()
	fmt.Println("Karasu", version, "http://"+addr+"/")
	logs.Record(diagnostics.Ready, "", time.Time{})
	select {
	case <-sigCtx.Done():
		drain, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if err := srv.Shutdown(drain); err != nil {
			cancelBase()
			_ = srv.Close()
		}
		<-ended
		return nil
	case err := <-ended:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}
