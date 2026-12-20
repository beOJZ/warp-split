package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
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
	apiAddr := flag.String("api-addr", "127.0.0.1:17895", "Local status HTTP API address")
	geoipPath := flag.String("geoip", "/data/adb/warp_split/data/geoip.dat", "Path to geoip.dat")
	geositePath := flag.String("geosite", "/data/adb/warp_split/data/geosite.dat", "Path to geosite.dat")
	cnDNS := flag.String("cn-dns", "223.5.5.5:53,119.29.29.29:53", "Comma-separated CN DNS upstreams")
	proxyDNS := flag.String("proxy-dns", "1.1.1.1:53,8.8.8.8:53", "Comma-separated Zero Trust DNS upstreams")
	customDirect := flag.String("custom-direct", "", "Custom direct domains")
	customProxy := flag.String("custom-proxy", "", "Custom Zero Trust domains")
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

	rt := router.New(
		*mode,
		geoIPMatcher,
		geoSiteMatcher,
		router.SplitRuleList(*customDirect),
		router.SplitRuleList(*customProxy),
	)

	dnsSrv := dns.NewServer(dns.Config{
		ListenV4:        "127.0.0.1:" + *dnsPort,
		ListenV6:        "[::1]:" + *dnsPort,
		DirectUpstreams: parseDNSList(*cnDNS),
		ProxyUpstreams:  parseDNSList(*proxyDNS),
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

	mux := http.NewServeMux()
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rt.GetStats())
	})
	apiSrv := &http.Server{
		Addr:              *apiAddr,
		Handler:           mux,
		ReadHeaderTimeout: 3 * time.Second,
	}
	go func() {
		if err := apiSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("WARN: status API stopped: %v", err)
		}
	}()
	defer apiSrv.Close()

	log.Printf("WARP Split Core ready (API=%s)", *apiAddr)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	log.Printf("WARP Split Core shutting down...")
}

func parseDNSList(raw string) []string {
	parts := strings.Split(raw, ",")
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !strings.Contains(p, ":") {
			p = p + ":53"
		}
		out = append(out, p)
	}
	return out
}
