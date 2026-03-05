package router

import (
	"crypto/md5"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type Config struct {
	Password       string `json:"password"`
	HTTPPort       int    `json:"httpPort"`
	HTTPSPort      int    `json:"httpsPort"`
	ActiveSiteName string `json:"activeSiteName"`
	Domain         string `json:"domain"`
	CertFile       string `json:"certFile"`
	KeyFile        string `json:"keyFile"`
}

type Site struct {
	Name   string `json:"name"`
	IP     string `json:"ip"`
	Port   int    `json:"port"`
	Scheme string `json:"scheme"`
}

type Data struct {
	Config Config `json:"config"`
	Sites  []Site `json:"sites"`
}

var (
	data            Data
	dataLock        sync.RWMutex
	initialPassword string
	loginAttempts   map[string]*LoginAttempt
	loginLock       sync.Mutex
)

type LoginAttempt struct {
	FailedCount int
	LockedUntil int64
}

func init() {
	loadData()
	loginAttempts = make(map[string]*LoginAttempt)
}

func SetInitialPassword(password string) {
	initialPassword = password
}

func GetConfig() Config {
	dataLock.RLock()
	defer dataLock.RUnlock()
	return data.Config
}

func GetDomain() string {
	dataLock.RLock()
	defer dataLock.RUnlock()
	return data.Config.Domain
}

func loadData() {
	dataLock.Lock()
	defer dataLock.Unlock()

	exePath, err := os.Executable()
	if err != nil {
		log.Printf("Error getting executable path: %v", err)
		return
	}
	exeDir := filepath.Dir(exePath)
	dataPath := filepath.Join(exeDir, "data.json")

	file, err := os.Open(dataPath)
	if err != nil {
		if os.IsNotExist(err) {
			password := "Admin123..."
			if initialPassword != "" {
				password = initialPassword
			}
			data = Data{
				Config: Config{
					Password:  password,
					HTTPPort:  8080,
					HTTPSPort: 8443,
					Domain:    "localhost",
					CertFile:  "",
					KeyFile:   "",
				},
				Sites: []Site{},
			}
			saveData()
			return
		}
		log.Printf("Error loading data: %v", err)
		return
	}
	defer file.Close()

	if err := json.NewDecoder(file).Decode(&data); err != nil {
		log.Printf("Error decoding data: %v", err)
	}
}

func saveData() {
	exePath, err := os.Executable()
	if err != nil {
		log.Printf("Error getting executable path: %v", err)
		return
	}
	exeDir := filepath.Dir(exePath)
	dataPath := filepath.Join(exeDir, "data.json")

	file, err := os.Create(dataPath)
	if err != nil {
		log.Printf("Error saving data: %v", err)
		return
	}
	defer file.Close()

	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(data); err != nil {
		log.Printf("Error encoding data: %v", err)
	}
}

func generateToken(password string) string {
	hash := md5.Sum([]byte(password))
	return fmt.Sprintf("%x", hash)
}

func verifyToken(token string) bool {
	expectedToken := generateToken(data.Config.Password)
	return token == expectedToken
}

func authMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("Authorization")
		if token == "" {
			token = r.URL.Query().Get("token")
		}
		if token == "" || !verifyToken(token) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "Unauthorized"})
			return
		}
		next(w, r)
	}
}

func SetupRoutesAPI(mux *http.ServeMux) {
	mux.HandleFunc("/api/login", handleLogin)
	mux.HandleFunc("/api/config", authMiddleware(handleConfig))
	mux.HandleFunc("/api/sites", authMiddleware(handleSites))
	mux.HandleFunc("/api/sites/add", authMiddleware(handleAddSite))
	mux.HandleFunc("/api/sites/delete", authMiddleware(handleDeleteSite))
	mux.HandleFunc("/api/sites/activate", authMiddleware(handleActivateSite))
}

func handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusMethodNotAllowed)
		json.NewEncoder(w).Encode(map[string]string{"error": "Method not allowed"})
		return
	}

	var req struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "Invalid request"})
		return
	}

	clientIP := r.RemoteAddr
	loginLock.Lock()
	attempt, exists := loginAttempts[clientIP]
	if !exists {
		attempt = &LoginAttempt{FailedCount: 0, LockedUntil: 0}
		loginAttempts[clientIP] = attempt
	}

	now := time.Now().Unix()
	if attempt.LockedUntil > now {
		remainingTime := attempt.LockedUntil - now
		log.Printf("Login attempt from %s blocked, %d seconds remaining", clientIP, remainingTime)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		json.NewEncoder(w).Encode(map[string]string{"error": "Too many attempts"})
		loginLock.Unlock()
		return
	}

	token := generateToken(req.Password)
	if !verifyToken(token) {
		attempt.FailedCount++
		if attempt.FailedCount >= 5 {
			attempt.LockedUntil = now + 600
			log.Printf("Login from %s locked for 10 minutes due to 5 failed attempts", clientIP)
		} else {
			log.Printf("Login failed from %s, attempt %d/5", clientIP, attempt.FailedCount)
		}
		loginLock.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		json.NewEncoder(w).Encode(map[string]string{"error": "Invalid password"})
		return
	}

	attempt.FailedCount = 0
	attempt.LockedUntil = 0
	loginLock.Unlock()

	log.Printf("Login successful from %s", clientIP)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"token": token})
}

func handleConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		var config Config
		if err := json.NewDecoder(r.Body).Decode(&config); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "Invalid request"})
			return
		}

		dataLock.Lock()
		data.Config.HTTPPort = config.HTTPPort
		data.Config.HTTPSPort = config.HTTPSPort
		data.Config.Domain = config.Domain
		dataLock.Unlock()

		saveData()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"status": "success"})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(data.Config)
}

func handleSites(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(data.Sites)
}

func handleAddSite(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusMethodNotAllowed)
		json.NewEncoder(w).Encode(map[string]string{"error": "Method not allowed"})
		return
	}

	var site Site
	if err := json.NewDecoder(r.Body).Decode(&site); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "Invalid request"})
		return
	}

	dataLock.Lock()
	data.Sites = append(data.Sites, site)
	dataLock.Unlock()

	saveData()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "success"})
}

func handleDeleteSite(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusMethodNotAllowed)
		json.NewEncoder(w).Encode(map[string]string{"error": "Method not allowed"})
		return
	}

	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "Invalid request"})
		return
	}

	dataLock.Lock()
	for i, site := range data.Sites {
		if site.Name == req.Name {
			data.Sites = append(data.Sites[:i], data.Sites[i+1:]...)
			break
		}
	}
	dataLock.Unlock()

	saveData()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "success"})
}

func handleActivateSite(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusMethodNotAllowed)
		json.NewEncoder(w).Encode(map[string]string{"error": "Method not allowed"})
		return
	}

	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "Invalid request"})
		return
	}

	dataLock.Lock()
	data.Config.ActiveSiteName = req.Name
	dataLock.Unlock()

	saveData()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "success"})
}

func CreateProxyHandler(scheme string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth" {
			token := r.URL.Query().Get("token")
			if token != "" {
				http.SetCookie(w, &http.Cookie{
					Name:     "proxy_token",
					Value:    token,
					Path:     "/",
					SameSite: http.SameSiteLaxMode,
				})
			}
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}

		token := r.Header.Get("X-Proxy-Token")
		if token == "" {
			token = r.URL.Query().Get("token")
		}
		if token == "" {
			if cookie, err := r.Cookie("proxy_token"); err == nil {
				token = cookie.Value
			}
		}

		if token == "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "Authentication required"})
			return
		}

		if !verifyToken(token) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "Invalid token"})
			return
		}

		http.SetCookie(w, &http.Cookie{
			Name:     "proxy_token",
			Value:    token,
			Path:     "/",
			SameSite: http.SameSiteLaxMode,
		})

		dataLock.RLock()
		activeSiteName := data.Config.ActiveSiteName
		dataLock.RUnlock()

		if activeSiteName == "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			json.NewEncoder(w).Encode(map[string]string{"error": "No active site"})
			return
		}

		dataLock.RLock()
		var targetSite *Site
		for i := range data.Sites {
			if data.Sites[i].Name == activeSiteName {
				targetSite = &data.Sites[i]
				break
			}
		}
		dataLock.RUnlock()

		if targetSite == nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			json.NewEncoder(w).Encode(map[string]string{"error": "Active site not found"})
			return
		}

		targetURL := &url.URL{
			Scheme: targetSite.Scheme,
			Host:   fmt.Sprintf("%s:%d", targetSite.IP, targetSite.Port),
		}

		proxy := httputil.NewSingleHostReverseProxy(targetURL)
		proxy.Transport = &http.Transport{
			MaxIdleConns:        100,
			IdleConnTimeout:     90 * time.Second,
			DisableCompression:  true,
			TLSHandshakeTimeout: 10 * time.Second,
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: true,
			},
		}

		proxy.Director = func(req *http.Request) {
			req.URL.Scheme = targetURL.Scheme
			req.URL.Host = targetURL.Host
			req.Host = r.Host
		}

		proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
			log.Printf("Proxy error: %v", err)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		}

		// r.Host = targetURL.Host
		// r.URL.Scheme = targetSite.Scheme
		proxy.ServeHTTP(w, r)
	})
}
