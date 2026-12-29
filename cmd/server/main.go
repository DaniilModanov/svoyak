// server запускает сетевую «Свою игру».
//
//	go run ./cmd/server                       # http://localhost:8080
//	go run ./cmd/server -addr :9000 -packs ./packs
//	go run ./cmd/server -web web/static        # клиент с диска, без пересборки
package main

import (
	"context"
	"flag"
	"log"
	"net"
	"os"
	"path/filepath"

	"svoyak/game"
	"svoyak/server"
	"svoyak/web"
)

func main() {
	addr := flag.String("addr", ":8080", "адрес HTTP-сервера")
	packs := flag.String("packs", "game_examples", "папка с пакетами .siq")
	webDir := flag.String("web", "", "раздавать клиент из этой папки вместо встроенного (для разработки)")
	uploads := flag.String("uploads", filepath.Join(os.TempDir(), "svoyak-uploads"), "папка для загруженных пакетов")
	flag.Parse()

	static := web.Static()
	if *webDir != "" {
		static = os.DirFS(*webDir)
	}

	srv, err := server.New(server.Options{
		PacksDir:  *packs,
		UploadDir: *uploads,
		Static:    static,
		Game:      game.DefaultConfig(),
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
