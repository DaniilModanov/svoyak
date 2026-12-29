// server запускает сетевую «Свою игру».
//
//	go run ./cmd/server                       # http://localhost:8080
//	go run ./cmd/server -addr :9000 -packs ./packs
//	go run ./cmd/server -web web/static        # клиент с диска, без пересборки
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"svoyak/game"
	"svoyak/server"
	"svoyak/web"
)

// minOfflineTimeout leaves room for a page reload and a short network drop: the
// browser itself waits a few seconds before it reconnects.
const minOfflineTimeout = 10 * time.Second

func main() {
	addr := flag.String("addr", ":8080", "адрес HTTP-сервера")
	packs := flag.String("packs", "game_examples", "папка с пакетами .siq")
	webDir := flag.String("web", "", "раздавать клиент из этой папки вместо встроенного (для разработки)")
	uploads := flag.String("uploads", filepath.Join(os.TempDir(), "svoyak-uploads"), "папка для загруженных пакетов")
	ipHeader := flag.String("client-ip-header", "",
		"заголовок с адресом игрока от прокси или туннеля, например CF-Connecting-IP (по умолчанию заголовкам не верим)")
	proxies := flag.String("trusted-proxies", "127.0.0.0/8,::1/128",
		"адреса и подсети прокси через запятую, от которых принимается -client-ip-header")
	config := game.DefaultConfig()
	flag.DurationVar(&config.OfflineTimeout, "offline-timeout", config.OfflineTimeout,
		"сколько ждать отключившегося, прежде чем освободить его место, например 5m или 90s")
	flag.Parse()

	if config.OfflineTimeout < minOfflineTimeout {
		log.Fatalf("offline-timeout: %v — слишком мало, нужно не меньше %v: столько занимает перезагрузка страницы",
			config.OfflineTimeout, minOfflineTimeout)
	}
	trusted, err := parseProxies(*proxies)
	if err != nil {
		log.Fatal(err)
	}

	static := web.Static()
	if *webDir != "" {
		static = os.DirFS(*webDir)
	}

	srv, err := server.New(server.Options{
		PacksDir:  *packs,
		UploadDir: *uploads,
		Static:    static,
		Game:      config,

		ClientIPHeader: *ipHeader,
		TrustedProxies: trusted,
	})
	if err != nil {
		log.Fatal(err)
	}

	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("Свояк запущен: %s (пакеты: %s)", displayURL(ln.Addr()), *packs)
	log.Fatal(srv.HTTPServer().Serve(ln))
}

// parseProxies reads a comma-separated list of addresses and subnets.
func parseProxies(list string) ([]netip.Prefix, error) {
	proxies := []netip.Prefix{}
	for item := range strings.SplitSeq(list, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if ip, err := netip.ParseAddr(item); err == nil {
			proxies = append(proxies, netip.PrefixFrom(ip, ip.BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(item)
		if err != nil {
			return nil, fmt.Errorf("trusted-proxies: %w", err)
		}
		proxies = append(proxies, p)
	}
	return proxies, nil
}

// displayURL turns a listener address into a URL to open in a browser:
// an unspecified host (":8080", "0.0.0.0", "[::]") becomes localhost.
func displayURL(a net.Addr) string {
	host, port, err := net.SplitHostPort(a.String())
	if err != nil {
		return "http://" + a.String()
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "localhost"
	}
	return "http://" + net.JoinHostPort(host, port)
}
