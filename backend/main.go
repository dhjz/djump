package main

import (
	"djump/service/router"
	"djump/service/utils"
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
)

//go:embed all:webapp
var f embed.FS

func main() {
	webPort := flag.Int("p", 42220, "Web UI port")
	flag.Parse()
	config := router.GetConfig()

	exePath, err := os.Executable()
	if err != nil {
		log.Printf("Error getting executable path: %v", err)
		return
	}
	exeDir := filepath.Dir(exePath)

	certFile := config.CertFile
	if certFile == "" {
		certFile = filepath.Join(exeDir, "cert.pem")
	}
	keyFile := config.KeyFile
	if keyFile == "" {
		keyFile = filepath.Join(exeDir, "key.pem")
	}

	if _, err := os.Stat(certFile); os.IsNotExist(err) {
		if _, err := os.Stat(keyFile); os.IsNotExist(err) {
			fmt.Printf("Certificate files not found, generating self-signed certificate for domain: %s...\n", config.Domain)
			if err := utils.GenerateSelfSignedCert(certFile, keyFile, config.Domain); err != nil {
				fmt.Printf("Failed to generate certificate: %v\n", err)
				fmt.Println("HTTPS proxy disabled")
			} else {
				fmt.Println("Self-signed certificate generated successfully")
			}
		}
	}

	go func() {
		addr := fmt.Sprintf(":%d", config.HTTPPort)
		fmt.Printf("HTTP Proxy starting on %s\n", addr)
		log.Fatal(http.ListenAndServe(addr, router.CreateProxyHandler("http")))
	}()

	if _, err := os.Stat(certFile); err == nil {
		if _, err := os.Stat(keyFile); err == nil {
			go func() {
				addr := fmt.Sprintf(":%d", config.HTTPSPort)
				fmt.Printf("HTTPS Proxy starting on %s\n", addr)
				log.Fatal(http.ListenAndServeTLS(addr, certFile, keyFile, router.CreateProxyHandler("https")))
			}()
		} else {
			fmt.Println("key.pem not found, HTTPS proxy disabled")
		}
	} else {
		fmt.Println("cert.pem not found, HTTPS proxy disabled")
	}

	webAddr := fmt.Sprintf(":%d", *webPort)
	mux := http.NewServeMux()

	st, _ := fs.Sub(f, "webapp")
	mux.Handle("/", http.StripPrefix("/", http.FileServer(http.FS(st))))

	router.SetupRoutesAPI(mux)

	fmt.Printf("Web UI starting on http://localhost%s\n", webAddr)
	log.Fatal(http.ListenAndServe(webAddr, mux))
}
