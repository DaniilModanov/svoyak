// server запускает сетевую «Свою игру».
//
//	go run ./cmd/server                       # http://localhost:8080
//	go run ./cmd/server -addr :9000 -packs ./packs
//	go run ./cmd/server -web web/static        # клиент с диска, без пересборки
package main

import (
	"flag"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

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

	var static fs.FS = web.Static()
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

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("Свояк запущен: %s (пакеты: %s)", displayURL(ln.Addr()), *packs)
	hs := &http.Server{Handler: srv, ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(hs.Serve(ln))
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
