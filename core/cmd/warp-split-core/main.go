package main

import (
	"flag"
	"fmt"
	"log"

	"os"
	"os/signal"
	"path/filepath"
	"regexp"

	"syscall"
	"time"

	"warp-split-core/internal/dns"
	"warp-split-core/internal/geo"
	"warp-split-core/internal/router"
	"warp-split-core/internal/tproxy"
)

// Release builds inject the version from module.prop.
var version = "dev"

func main() {
	action := flag.String("geo-action", "", "check or update databases without starting the proxy")
	dir := flag.String("geo-dir", "/data/adb/warp_split/data", "database storage")
	showVersion := flag.Bool("version", false, "print core version")
	mode := flag.String("mode", "bypass_cn", "routing mode: bypass_cn or global")
	tproxyPort := flag.String("tproxy-port", "7894", "TPROXY listen port")
	dnsPort := flag.String("dns-port", "1053", "Split DNS listen port")
	socket := flag.String("socket", "/data/adb/warp_split/run/core.sock", "private management socket")
	ctl := flag.String("ctl", "", "management command")
	logging := flag.Bool("logging", true, "retain recent connection records")
	geoipPath := flag.String("geoip", "/data/adb/warp_split/data/geoip.dat", "Path to geoip.dat")
	geositePath := flag.String("geosite", "/data/adb/warp_split/data/geosite.dat", "Path to geosite.dat")
	cnDNS := flag.String("cn-dns", "223.5.5.5:53,119.29.29.29:53", "Comma-separated CN DNS upstreams")
	proxyDNS := flag.String("proxy-dns", "1.1.1.1:53,8.8.8.8:53", "Comma-separated Zero Trust DNS upstreams")
	customDirect := flag.String("custom-direct", "", "Custom direct domains")
	customProxy := flag.String("custom-proxy", "", "Custom Zero Trust domains")
	autoD := flag.Bool("auto-direct", false, "adaptive direct DNS")
	autoP := flag.Bool("auto-proxy", false, "adaptive tunnel DNS")
	profile := flag.String("network", "unknown", "network memory key")
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return
	}
	if *action != "" {
		if *action != "check" && *action != "update" {
			log.Fatal("invalid geo-action")
		}
		if err := syncGeo(*dir, *action == "update", fetch, validateDB); err != nil {
			log.Fatal(err)
		}
		return
	}
	config := policy{*cnDNS, *proxyDNS, *customDirect, *customProxy, *logging, *autoD, *autoP}
	if *ctl != "" {
		if err := call(*socket, request{*ctl, config}); err != nil {
			log.Fatal(err)
		}
		return
	}
	log.SetFlags(log.LstdFlags)
	log.Printf("WARP Split Core %s starting (mode=%s, tproxy=:%s, dns=:%s)", version, *mode, *tproxyPort, *dnsPort)

	geoIPMatcher, err := geo.LoadGeoIP(*geoipPath, []string{"cn", "private"})
	if err != nil {
		log.Printf("WARN: failed to load geoip.dat (%s): %v (continuing with empty GeoIP)", *geoipPath, err)
		geoIPMatcher = geo.NewGeoIPMatcher()
	} else {
		log.Printf("Loaded geoip.dat: %d CN/private CIDRs", geoIPMatcher.Count())
	}

	geoSiteMatcher, err := geo.LoadGeoSite(*geositePath, []string{"cn", "private"})
	if err != nil {
		log.Printf("WARN: failed to load geosite.dat (%s): %v (continuing with empty GeoSite)", *geositePath, err)
		geoSiteMatcher = geo.NewGeoSiteMatcher()
	} else {
		log.Printf("Loaded geosite.dat: %d CN/private domain rules", geoSiteMatcher.Count())
	}

	rt := router.New(*mode, geoIPMatcher, geoSiteMatcher, nil, nil)
	if err := config.apply(rt); err != nil {
		log.Fatal(err)
	}
	var history string
	if regexp.MustCompile("^(sim-[0-9]+|wifi-[a-f0-9]{16})$").MatchString(*profile) {
		history = filepath.Join(filepath.Dir(filepath.Dir(*socket)), "dns-memory", *profile+".json")
	}
	dnsSrv := dns.NewServer(dns.Config{HistoryPath: history,
		ListenV4: "127.0.0.1:" + *dnsPort,
		ListenV6: "[::1]:" + *dnsPort,
	}, rt)
	if err := dnsSrv.Start(); err != nil {
		log.Fatalf("FATAL: failed to start Split DNS server: %v", err)
	}
	defer dnsSrv.Close()

	tcpSrv := tproxy.NewTCPServer(rt)
	if err := tcpSrv.Start("127.0.0.1:"+*tproxyPort, "[::1]:"+*tproxyPort); err != nil {
		log.Fatalf("FATAL: failed to start TPROXY TCP server: %v", err)
	}
	defer tcpSrv.Close()

	udpSrv := tproxy.NewUDPServer(rt)
	if err := udpSrv.Start("127.0.0.1:"+*tproxyPort, "[::1]:"+*tproxyPort); err != nil {
		log.Fatalf("FATAL: failed to start TPROXY UDP server: %v", err)
	}
	defer udpSrv.Close()

	mgr := &manager{udp: udpSrv, rt: rt, dns: dnsSrv, ipPath: *geoipPath, sitePath: *geositePath, started: time.Now()}
	listener, err := mgr.listen(*socket)
	if err != nil {
		log.Fatal(err)
	}
	defer listener.Close()
	log.Printf("WARP Split Core ready (UDS=%s)", *socket)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	log.Printf("WARP Split Core shutting down...")
}
