// server запускает сетевую «Свою игру».
//
//	go run ./cmd/server                       # http://localhost:8080
//	go run ./cmd/server -addr :9000 -packs ./packs
//	go run ./cmd/server -web web/static        # клиент с диска, без пересборки
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"svoyak/internal/entity"
	"svoyak/internal/httpapi"
	"svoyak/web"
)

// minOfflineTimeout leaves room for a page reload and a short network drop: the
// browser itself waits a few seconds before it reconnects.
const minOfflineTimeout = 10 * time.Second

// maxHostKeyFile is more than any key takes.
const maxHostKeyFile = 4096

var (
	errNoHostKey      = errors.New("host-key-file: в файле нет ключа")
	errOfflineTimeout = errors.New("offline-timeout: слишком мало")
	errSavesPublic    = errors.New("saves: папка внутри -web, её содержимое увидели бы все")
)

// flags are the command line of the server.
type flags struct {
	addr, packs, webDir, uploads, saves, ipHeader, proxies, hostKeyFile, instance string

	offlineTimeout time.Duration
}

func main() {
	var f flags
	flag.StringVar(&f.addr, "addr", ":8080", "адрес HTTP-сервера")
	flag.StringVar(&f.packs, "packs", "game_examples", "папка с пакетами .siq")
	flag.StringVar(&f.webDir, "web", "", "раздавать клиент из этой папки вместо встроенного (для разработки)")
	flag.StringVar(&f.uploads, "uploads", dataDir("uploads"), "папка для загруженных пакетов")
	flag.StringVar(&f.saves, "saves", dataDir("saves"),
		"папка для сохранённых игр, доступная только владельцу; пустая строка — не сохранять")
	flag.StringVar(&f.ipHeader, "client-ip-header", "",
		"заголовок с адресом игрока от прокси или туннеля, например CF-Connecting-IP (по умолчанию заголовкам не верим)")
	flag.StringVar(&f.proxies, "trusted-proxies", "127.0.0.0/8,::1/128",
		"адреса и подсети прокси через запятую, от которых принимается -client-ip-header")
	flag.StringVar(&f.hostKeyFile, "host-key-file", "",
		"файл с ключом хозяина («-» — stdin): без ключа нельзя загружать пакеты, создавать комнаты и видеть их список")
	flag.StringVar(&f.instance, "instance", "",
		"метка запуска, которую вернёт GET /api/host: по ней скрипт узнаёт свой сервер")
	flag.DurationVar(&f.offlineTimeout, "offline-timeout", entity.DefaultConfig().OfflineTimeout,
		"сколько ждать отключившегося, прежде чем освободить его место, например 5m или 90s")
	flag.Parse()

	if err := run(f); err != nil {
		log.Fatal(err)
	}
}

// run serves until SIGINT or SIGTERM, and then shuts down. Go delivers both on
// Windows too: Ctrl+C as SIGINT, closing the console window as SIGTERM.
func run(f flags) error {
	config, err := gameConfig(f.offlineTimeout)
	if err != nil {
		return err
	}
	trusted, err := parseProxies(f.proxies)
	if err != nil {
		return err
	}
	hostKey, err := readHostKey(f.hostKeyFile, os.Stdin)
	if err != nil {
		return err
	}

	static := web.Static()
	if f.webDir != "" {
		// Unlike DirFS, a Root does not follow links out of the folder.
		root, openErr := os.OpenRoot(f.webDir)
		if openErr != nil {
			return fmt.Errorf("web: %w", openErr)
		}
		defer closeRoot(root)
		if f.saves != "" && inside(f.webDir, f.saves) {
			return fmt.Errorf("%w: %s", errSavesPublic, f.saves)
		}
		static = root.FS()
	}

	ctx, release := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer release()
	forget := context.AfterFunc(ctx, func() {
		release() // the next signal is not caught and ends the process at once
		log.Printf("останавливаемся (%v); ещё один сигнал — остановиться без ожидания", context.Cause(ctx))
	})
	defer forget() // the last release is not a signal

	// The address comes first: a second server started by mistake must fail
	// before it touches the games and uploads of the first one.
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", f.addr)
	if err != nil {
		return fmt.Errorf("запуск: %w", err)
	}
	srv, err := httpapi.New(&httpapi.Options{
		PacksDir:  f.packs,
		UploadDir: f.uploads,
		SaveDir:   f.saves,
		Static:    static,
		Game:      config,

		ClientIPHeader: f.ipHeader,
		TrustedProxies: trusted,
		HostKey:        hostKey,
		Instance:       f.instance,
	})
	if err != nil {
		return fmt.Errorf("запуск: %w", errors.Join(err, ln.Close()))
	}
	log.Printf("Свояк запущен: %s (пакеты: %s)", displayURL(ln.Addr()), f.packs)
	if err := srv.Serve(ctx, ln); err != nil {
		return fmt.Errorf("работа сервера: %w", err)
	}
	log.Print("Свояк остановлен")
	return nil
}

func closeRoot(root *os.Root) {
	if err := root.Close(); err != nil {
		log.Print(err)
	}
}

func gameConfig(offlineTimeout time.Duration) (entity.Config, error) {
	config := entity.DefaultConfig()
	config.OfflineTimeout = offlineTimeout
	if offlineTimeout < minOfflineTimeout {
		return config, fmt.Errorf("%w: %v, нужно не меньше %v: столько занимает перезагрузка страницы",
			errOfflineTimeout, offlineTimeout, minOfflineTimeout)
	}
	return config, nil
}

// readHostKey takes the key from a file: the command line would show it to
// everybody on this computer.
func readHostKey(path string, stdin io.Reader) (string, error) {
	if path == "" {
		return "", nil
	}
	var data []byte
	var err error
	if path == "-" {
		data, err = io.ReadAll(io.LimitReader(stdin, maxHostKeyFile))
	} else {
		data, err = os.ReadFile(path) //nolint:gosec // G304: путь задаёт владелец сервера
	}
	if err != nil {
		return "", fmt.Errorf("host-key-file: %w", err)
	}
	key := strings.TrimSpace(string(data))
	if key == "" { // a server without a key would be open to everybody
		return "", errNoHostKey
	}
	return key, nil
}

// dataDir is the default place of a data folder. It is in the owner's profile:
// systems clean their folder for temporary files, and games must outlive that.
func dataDir(name string) string {
	base, err := os.UserConfigDir()
	if err != nil {
		base = os.TempDir()
	}
	return filepath.Join(base, "svoyak", name)
}

// inside reports that path is dir or something in it, whatever links lead there
// and however the names are spelled. The end of path need not exist yet.
func inside(dir, path string) bool {
	outer, err := os.Stat(dir)
	if err != nil {
		return false
	}
	for p := resolve(path); ; p = filepath.Dir(p) {
		if info, err := os.Stat(p); err == nil && os.SameFile(outer, info) {
			return true
		}
		if p == filepath.Dir(p) {
			return false
		}
	}
}

// resolve follows the links in the part of path that exists.
func resolve(path string) string {
	path, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	rest := ""
	for p := path; ; p = filepath.Dir(p) {
		if target, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(target, rest)
		}
		if p == filepath.Dir(p) {
			return path
		}
		rest = filepath.Join(filepath.Base(p), rest)
	}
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
