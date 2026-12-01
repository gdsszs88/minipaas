package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed web/*
var webFiles embed.FS

type Server struct {
	ID                 string    `json:"id"`
	Name               string    `json:"name"`
	Host               string    `json:"host"`
	Port               int       `json:"port"`
	User               string    `json:"user"`
	Status             string    `json:"status"`
	K3sVersion         string    `json:"k3sVersion,omitempty"`
	CPU                int       `json:"cpu,omitempty"`
	MemoryMB           int       `json:"memoryMB,omitempty"`
	DiskGB             int       `json:"diskGB,omitempty"`
	LastSeenAt         time.Time `json:"lastSeenAt,omitempty"`
	CreatedAt          time.Time `json:"createdAt"`
	Description        string    `json:"description,omitempty"`
	AuthType           string    `json:"authType,omitempty"`
	Credential         string    `json:"credential,omitempty"`
	HostKeyFingerprint string    `json:"hostKeyFingerprint,omitempty"`
	EnvironmentReady   bool      `json:"environmentReady,omitempty"`
	EnvironmentChecked time.Time `json:"environmentCheckedAt,omitempty"`
}

type Variable struct {
	Key            string `json:"key"`
	Value          string `json:"value,omitempty"`
	EncryptedValue string `json:"encryptedValue,omitempty"`
	Secret         bool   `json:"secret"`
	Required       bool   `json:"required,omitempty"`
}

type Domain struct {
	Host       string `json:"host"`
	HTTPS      bool   `json:"https"`
	Status     string `json:"status"`
	TargetPort int    `json:"targetPort"`
}

type ProxyHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type ProxyRoute struct {
	ID                string        `json:"id"`
	AppID             string        `json:"appId"`
	Name              string        `json:"name"`
	ProxyType         string        `json:"proxyType,omitempty"`
	SupabaseProjectID string        `json:"supabaseProjectId,omitempty"`
	Enabled           bool          `json:"enabled"`
	PathPrefix        string        `json:"pathPrefix"`
	Upstream          string        `json:"upstream"`
	StripPrefix       bool          `json:"stripPrefix"`
	UpstreamHost      string        `json:"upstreamHost,omitempty"`
	Streaming         bool          `json:"streaming"`
	RequestHeaders    []ProxyHeader `json:"requestHeaders,omitempty"`
	Sort              int           `json:"sort"`
}

type SubscriptionRouting struct {
	AppID             string   `json:"appId"`
	SupabaseProjectID string   `json:"supabaseProjectId,omitempty"`
	Enabled           bool     `json:"enabled"`
	Domains           []string `json:"domains,omitempty"`
	Upstream          string   `json:"upstream"`
	UpstreamHost      string   `json:"upstreamHost"`
	AuthorizationURL  string   `json:"authorizationUrl"`
}

type DeploymentRevision struct {
	ID         string    `json:"id"`
	Image      string    `json:"image"`
	GitCommit  string    `json:"gitCommit,omitempty"`
	DeployedAt time.Time `json:"deployedAt"`
	Reason     string    `json:"reason,omitempty"`
}

type App struct {
	ID              string               `json:"id"`
	Name            string               `json:"name"`
	ServerID        string               `json:"serverId"`
	SourceType      string               `json:"sourceType"`
	Repository      string               `json:"repository,omitempty"`
	Branch          string               `json:"branch,omitempty"`
	BuildType       string               `json:"buildType"`
	Status          string               `json:"status"`
	Image           string               `json:"image,omitempty"`
	ArchiveName     string               `json:"archiveName,omitempty"`
	UploadPath      string               `json:"-"`
	Port            int                  `json:"port,omitempty"`
	DeployLog       string               `json:"deployLog,omitempty"`
	DeployedAt      time.Time            `json:"deployedAt,omitempty"`
	DatabaseID      string               `json:"databaseId,omitempty"`
	Variables       []Variable           `json:"variables,omitempty"`
	Domains         []Domain             `json:"domains,omitempty"`
	ProxyRoutes     []ProxyRoute         `json:"proxyRoutes,omitempty"`
	CreatedAt       time.Time            `json:"createdAt"`
	UpdatedAt       time.Time            `json:"updatedAt"`
	ManagedMode     string               `json:"managedMode,omitempty"`
	Namespace       string               `json:"namespace,omitempty"`
	Workload        string               `json:"workload,omitempty"`
	ServiceName     string               `json:"serviceName,omitempty"`
	AutoDeploy      bool                 `json:"autoDeploy,omitempty"`
	GitCommit       string               `json:"gitCommit,omitempty"`
	GitCheckedAt    time.Time            `json:"gitCheckedAt,omitempty"`
	AutoDeployError string               `json:"autoDeployError,omitempty"`
	Revisions       []DeploymentRevision `json:"revisions,omitempty"`
}

// AppView 是 GET /api/apps 的返回结构：在 App 之上补一个集群里真实的工作负载名。
// 不把工作负载名存进 App，是因为 App 会被持久化到 state.json，
// 而名字只是派生值，存下来会出现「改了应用名、记录里还是旧名」的不一致。
type AppView struct {
	App
	DeploymentName string `json:"deploymentName"`
	// VolumeName / VolumeMount 取自集群里工作负载的真实挂载，不靠命名推算。
	// VolumeVerified 为 false 时表示这次没能读到集群（例如 SSH 不通），
	// 此时前端显示「卷状态未知」，不能当成「未挂卷」。
	VolumeName     string `json:"volumeName,omitempty"`
	VolumeMount    string `json:"volumeMount,omitempty"`
	VolumeVerified bool   `json:"volumeVerified"`
}

// appDeploymentName 返回应用在集群中的工作负载名。
// 已接管的现有服务用自己的 Workload；原生管理的按 kubeName + idSuffix 拼接，
// 与建工作负载时的命名规则保持一致。
func appDeploymentName(app App) string {
	if strings.TrimSpace(app.Workload) != "" {
		return app.Workload
	}
	return "mp-" + kubeName(app.Name) + "-" + idSuffix(app.ID)
}

type Database struct {
	ID             string           `json:"id"`
	Name           string           `json:"name"`
	Engine         string           `json:"engine"`
	Version        string           `json:"version"`
	ServerID       string           `json:"serverId"`
	Status         string           `json:"status"`
	StorageGB      int              `json:"storageGB"`
	Username       string           `json:"username,omitempty"`
	DatabaseName   string           `json:"databaseName,omitempty"`
	Host           string           `json:"host,omitempty"`
	Port           int              `json:"port,omitempty"`
	PasswordCipher string           `json:"passwordCipher,omitempty"`
	CreatedAt      time.Time        `json:"createdAt"`
	ManagedMode    string           `json:"managedMode,omitempty"`
	Namespace      string           `json:"namespace,omitempty"`
	Workload       string           `json:"workload,omitempty"`
	ServiceName    string           `json:"serviceName,omitempty"`
	PVCName        string           `json:"pvcName,omitempty"`
	Backups        []DatabaseBackup `json:"backups,omitempty"`
}

type DatabaseBackup struct {
	ID         string    `json:"id"`
	Filename   string    `json:"filename"`
	RemotePath string    `json:"remotePath,omitempty"`
	Size       int64     `json:"size"`
	CreatedAt  time.Time `json:"createdAt"`
	Reason     string    `json:"reason,omitempty"`
}

type AuditEvent struct {
	ID        string         `json:"id"`
	Action    string         `json:"action"`
	Resource  string         `json:"resource"`
	Message   string         `json:"message"`
	Metadata  map[string]any `json:"metadata,omitempty"`
	CreatedAt time.Time      `json:"createdAt"`
}

type State struct {
	Servers             []Server              `json:"servers"`
	Apps                []App                 `json:"apps"`
	Databases           []Database            `json:"databases"`
	Audit               []AuditEvent          `json:"audit"`
	SubscriptionRouting SubscriptionRouting   `json:"subscriptionRouting,omitempty"` // legacy v1.13.0 migration input
	SubscriptionRoutes  []SubscriptionRouting `json:"subscriptionRoutes,omitempty"`
	CaddyBaseConfigs    map[string]string     `json:"caddyBaseConfigs,omitempty"`
}

type Store struct {
	mu   sync.RWMutex
	path string
	data State
}

func OpenStore(path string) (*Store, error) {
	s := &Store{path: path, data: State{Servers: []Server{}, Apps: []App{}, Databases: []Database{}, Audit: []AuditEvent{}}}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, s.saveLocked()
	}
	if err != nil {
		return nil, err
	}
	if len(b) > 0 {
		if err := json.Unmarshal(b, &s.data); err != nil {
			return nil, fmt.Errorf("decode state: %w", err)
		}
	}
	return s, nil
}

func (s *Store) saveLocked() error {
	b, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func (s *Store) Snapshot() State {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, _ := json.Marshal(s.data)
	var out State
	_ = json.Unmarshal(b, &out)
	return out
}

func (s *Store) mutate(fn func(*State) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := fn(&s.data); err != nil {
		return err
	}
	return s.saveLocked()
}

type session struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"createdAt"`
	LastSeen  time.Time `json:"lastSeenAt"`
	Expires   time.Time `json:"expires"`
	IP        string    `json:"ip"`
	UserAgent string    `json:"userAgent"`
}

type loginFailure struct {
	Count        int
	WindowStart  time.Time
	BlockedUntil time.Time
}

type API struct {
	store         *Store
	password      [32]byte
	passwordMu    sync.RWMutex
	sessions      map[string]session
	sessionMu     sync.Mutex
	sessionTTL    time.Duration
	loginFailures map[string]loginFailure
	loginMu       sync.Mutex
	secrets       *SecretBox
	dataDir       string
	setupJobs     map[string]*SetupJob
	setupMu       sync.RWMutex
	recoveryJobs  map[string]*RecoveryJob
	recoveryMu    sync.RWMutex
	deployMu      sync.Mutex
	activeDeploys map[string]string
	caddyMu       sync.Mutex

	maintenance        *MaintenanceStore
	maintenanceMu      sync.Mutex
	maintenanceRunning bool

	// volumeCache 缓存工作负载的持久卷挂载情况，供应用列表展示。
	volumeCache volumeCache
}

func (a *API) passwordMatches(value string) bool {
	given := sha256.Sum256([]byte(value))
	a.passwordMu.RLock()
	defer a.passwordMu.RUnlock()
	return subtle.ConstantTimeCompare(given[:], a.password[:]) == 1
}

func (a *API) sessionsPath() string { return filepath.Join(a.dataDir, "sessions.json") }

func sessionID(token string) string {
	hash := sha256.Sum256([]byte(token))
	return hex.EncodeToString(hash[:8])
}

func clientIP(r *http.Request) string {
	if forwarded := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-For"), ",")[0]); forwarded != "" {
		return forwarded
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

func requestIsHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]), "https")
}

func (a *API) loadSessions() {
	b, err := os.ReadFile(a.sessionsPath())
	if err != nil {
		return
	}
	var saved map[string]session
	if json.Unmarshal(b, &saved) != nil {
		return
	}
	now := time.Now()
	for token, item := range saved {
		if item.Expires.After(now) {
			if item.ID == "" {
				item.ID = sessionID(token)
			}
			if item.CreatedAt.IsZero() {
				item.CreatedAt = now
			}
			if item.LastSeen.IsZero() {
				item.LastSeen = item.CreatedAt
			}
			a.sessions[token] = item
		}
	}
}

func (a *API) saveSessionsLocked() {
	b, err := json.Marshal(a.sessions)
	if err != nil {
		return
	}
	tmp := a.sessionsPath() + ".tmp"
	if os.WriteFile(tmp, b, 0600) == nil {
		_ = os.Rename(tmp, a.sessionsPath())
	}
}

func (a *API) recordSecurityAudit(action, message string, r *http.Request, metadata map[string]any) {
	if metadata == nil {
		metadata = map[string]any{}
	}
	metadata["ip"] = clientIP(r)
	metadata["userAgent"] = r.UserAgent()
	_ = a.store.mutate(func(s *State) error {
		appendAudit(s, action, "account", message, metadata)
		return nil
	})
}

func newID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func decodeJSON(r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(nil, r.Body, 2<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("request body must contain one JSON object")
	}
	return nil
}

func (a *API) login(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	var input struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	ip := clientIP(r)
	now := time.Now()
	a.loginMu.Lock()
	failure := a.loginFailures[ip]
	if failure.BlockedUntil.After(now) {
		retry := int(time.Until(failure.BlockedUntil).Seconds()) + 1
		a.loginMu.Unlock()
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "登录失败次数过多，请稍后再试"})
		return
	}
	a.loginMu.Unlock()
	if !a.passwordMatches(input.Password) {
		a.loginMu.Lock()
		failure = a.loginFailures[ip]
		if failure.WindowStart.IsZero() || now.Sub(failure.WindowStart) > 10*time.Minute {
			failure = loginFailure{WindowStart: now}
		}
		failure.Count++
		justBlocked := false
		if failure.Count >= 5 {
			failure.BlockedUntil = now.Add(10 * time.Minute)
			justBlocked = failure.Count == 5
		}
		a.loginFailures[ip] = failure
		a.loginMu.Unlock()
		time.Sleep(300 * time.Millisecond)
		if failure.BlockedUntil.After(now) {
			if justBlocked {
				a.recordSecurityAudit("security.login_blocked", "登录失败过多，来源 IP 已临时锁定", r, nil)
			}
			w.Header().Set("Retry-After", "600")
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "登录失败次数过多，已临时锁定 10 分钟"})
		} else {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "密码不正确"})
		}
		return
	}
	a.loginMu.Lock()
	delete(a.loginFailures, ip)
	a.loginMu.Unlock()
	token := newID("sess") + newID("")
	expires := now.Add(a.sessionTTL)
	a.sessionMu.Lock()
	a.sessions[token] = session{ID: sessionID(token), CreatedAt: now, LastSeen: now, Expires: expires, IP: ip, UserAgent: r.UserAgent()}
	a.saveSessionsLocked()
	a.sessionMu.Unlock()
	a.recordSecurityAudit("security.login", "管理员登录成功", r, map[string]any{"sessionId": sessionID(token)})
	http.SetCookie(w, &http.Cookie{Name: "minipaas_session", Value: token, Path: "/", HttpOnly: true, Secure: requestIsHTTPS(r), SameSite: http.SameSiteStrictMode, MaxAge: int(a.sessionTTL.Seconds())})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "expiresAt": expires})
}

func (a *API) accountSessions(w http.ResponseWriter, r *http.Request) {
	current := ""
	if c, err := r.Cookie("minipaas_session"); err == nil {
		current = c.Value
	}
	if r.Method == http.MethodDelete {
		id := r.PathValue("id")
		removedCurrent := false
		a.sessionMu.Lock()
		for token, item := range a.sessions {
			if item.ID == id {
				delete(a.sessions, token)
				removedCurrent = token == current
				break
			}
		}
		a.saveSessionsLocked()
		a.sessionMu.Unlock()
		a.recordSecurityAudit("security.session_revoked", "已退出一个登录设备", r, map[string]any{"sessionId": id, "current": removedCurrent})
		if removedCurrent {
			http.SetCookie(w, &http.Cookie{Name: "minipaas_session", Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: requestIsHTTPS(r), SameSite: http.SameSiteStrictMode})
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "current": removedCurrent})
		return
	}
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	a.sessionMu.Lock()
	items := make([]map[string]any, 0, len(a.sessions))
	for token, item := range a.sessions {
		items = append(items, map[string]any{"id": item.ID, "createdAt": item.CreatedAt, "lastSeenAt": item.LastSeen, "expiresAt": item.Expires, "ip": item.IP, "userAgent": item.UserAgent, "current": token == current})
	}
	a.sessionMu.Unlock()
	sort.Slice(items, func(i, j int) bool {
		return items[i]["lastSeenAt"].(time.Time).After(items[j]["lastSeenAt"].(time.Time))
	})
	writeJSON(w, http.StatusOK, map[string]any{"sessions": items})
}

func (a *API) changePassword(w http.ResponseWriter, r *http.Request) {
	var input struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if !a.passwordMatches(input.CurrentPassword) {
		writeJSON(w, 403, map[string]string{"error": "当前密码不正确"})
		return
	}
	if input.NewPassword == "" {
		writeJSON(w, 400, map[string]string{"error": "新密码不能为空"})
		return
	}
	if input.CurrentPassword == input.NewPassword {
		writeJSON(w, 400, map[string]string{"error": "新密码不能与当前密码相同"})
		return
	}
	hash := sha256.Sum256([]byte(input.NewPassword))
	if err := os.WriteFile(filepath.Join(a.dataDir, "admin-password.sha256"), []byte(hex.EncodeToString(hash[:])+"\n"), 0600); err != nil {
		writeJSON(w, 500, map[string]string{"error": "保存新密码失败"})
		return
	}
	a.passwordMu.Lock()
	a.password = hash
	a.passwordMu.Unlock()
	currentToken := ""
	if c, err := r.Cookie("minipaas_session"); err == nil {
		currentToken = c.Value
	}
	a.sessionMu.Lock()
	for token := range a.sessions {
		if token != currentToken {
			delete(a.sessions, token)
		}
	}
	a.saveSessionsLocked()
	a.sessionMu.Unlock()
	a.recordSecurityAudit("security.password_changed", "管理员密码已修改，其他设备已退出", r, nil)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (a *API) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie("minipaas_session"); err == nil {
		a.sessionMu.Lock()
		delete(a.sessions, c.Value)
		a.saveSessionsLocked()
		a.sessionMu.Unlock()
	}
	a.recordSecurityAudit("security.logout", "管理员主动退出登录", r, nil)
	http.SetCookie(w, &http.Cookie{Name: "minipaas_session", Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: requestIsHTTPS(r), SameSite: http.SameSiteStrictMode})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *API) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie("minipaas_session")
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		a.sessionMu.Lock()
		s, ok := a.sessions[c.Value]
		if ok && time.Now().After(s.Expires) {
			delete(a.sessions, c.Value)
			a.saveSessionsLocked()
			ok = false
		}
		if ok && time.Since(s.LastSeen) > 5*time.Minute {
			s.LastSeen = time.Now()
			a.sessions[c.Value] = s
			a.saveSessionsLocked()
		}
		a.sessionMu.Unlock()
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *API) dashboard(w http.ResponseWriter, _ *http.Request) {
	s := a.store.Snapshot()
	writeJSON(w, http.StatusOK, map[string]any{
		"servers": len(s.Servers), "onlineServers": countServers(s.Servers, "online"),
		"apps": len(s.Apps), "runningApps": countApps(s.Apps, "running"),
		"databases": len(s.Databases), "audit": lastAudit(s.Audit, 8),
	})
}

func (a *API) auditLog(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s := a.store.Snapshot()
		writeJSON(w, http.StatusOK, map[string]any{"events": s.Audit, "count": len(s.Audit)})
	case http.MethodDelete:
		days, err := strconv.Atoi(r.URL.Query().Get("days"))
		if err != nil || days < 1 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "days 必须是大于 0 的整数"})
			return
		}
		cutoff := time.Now().AddDate(0, 0, -days)
		removed := 0
		err = a.store.mutate(func(s *State) error {
			kept := s.Audit[:0]
			for _, event := range s.Audit {
				if event.CreatedAt.Before(cutoff) {
					removed++
				} else {
					kept = append(kept, event)
				}
			}
			s.Audit = kept
			appendAudit(s, "audit.cleanup", "audit", fmt.Sprintf("已清理 %d 条超过 %d 天的操作记录", removed, days), map[string]any{"removed": removed, "days": days})
			return nil
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": removed})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	}
}

func countServers(items []Server, status string) int {
	n := 0
	for _, v := range items {
		if v.Status == status {
			n++
		}
	}
	return n
}
func countApps(items []App, status string) int {
	n := 0
	for _, v := range items {
		if v.Status == status {
			n++
		}
	}
	return n
}
func lastAudit(items []AuditEvent, n int) []AuditEvent {
	if len(items) <= n {
		return items
	}
	return items[len(items)-n:]
}

func (a *API) servers(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items := a.store.Snapshot().Servers
		for i := range items {
			items[i].Credential = ""
		}
		writeJSON(w, http.StatusOK, items)
	case http.MethodPost:
		var request struct {
			Server
			PrivateKey string `json:"privateKey"`
			Password   string `json:"password"`
		}
		if err := decodeJSON(r, &request); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		input := request.Server
		input.Name = strings.TrimSpace(input.Name)
		input.Host = strings.TrimSpace(input.Host)
		input.User = strings.TrimSpace(input.User)
		if input.Name == "" || input.Host == "" {
			writeJSON(w, 400, map[string]string{"error": "名称和主机不能为空"})
			return
		}
		if input.Port == 0 {
			input.Port = 22
		}
		if input.User == "" {
			input.User = "root"
		}
		if err := validateSSHAddress(input.Host, input.Port, input.User); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		if input.AuthType == "" {
			input.AuthType = "privateKey"
		}
		if input.AuthType != "privateKey" && input.AuthType != "password" {
			writeJSON(w, 400, map[string]string{"error": "SSH 登录方式不正确"})
			return
		}
		credential := request.PrivateKey
		if input.AuthType == "password" {
			credential = request.Password
		}
		if credential == "" {
			writeJSON(w, 400, map[string]string{"error": map[bool]string{true: "必须提供 SSH 密码", false: "必须提供 SSH 私钥"}[input.AuthType == "password"]})
			return
		}
		ciphertext, err := a.secrets.Encrypt([]byte(credential))
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": "无法加密私钥"})
			return
		}
		input.Credential = ciphertext
		input.ID, input.Status, input.CreatedAt = newID("srv"), "pending", time.Now()
		err = a.store.mutate(func(s *State) error {
			s.Servers = append(s.Servers, input)
			appendAudit(s, "server.create", input.ID, "已添加服务器 "+input.Name, nil)
			return nil
		})
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		input.Credential = ""
		writeJSON(w, http.StatusCreated, input)
	default:
		writeJSON(w, 405, map[string]string{"error": "method not allowed"})
	}
}

func (a *API) serverAction(w http.ResponseWriter, r *http.Request) {
	id, action := r.PathValue("id"), r.PathValue("action")
	var target Server
	found := false
	for _, item := range a.store.Snapshot().Servers {
		if item.ID == id {
			target, found = item, true
			break
		}
	}
	if !found {
		writeJSON(w, 404, map[string]string{"error": "服务器不存在"})
		return
	}
	key, err := a.secrets.Decrypt(target.Credential)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法读取服务器凭据"})
		return
	}
	client := RemoteClient{Server: target, PrivateKey: key}
	switch action {
	case "test":
		info, err := client.Probe(r.Context())
		if err != nil {
			a.updateServerProbe(id, "offline", RemoteInfo{})
			writeJSON(w, 502, map[string]string{"error": err.Error()})
			return
		}
		a.updateServerProbe(id, "online", info)
		writeJSON(w, 200, info)
	case "bootstrap":
		result, err := client.BootstrapK3s(r.Context())
		if err != nil {
			writeJSON(w, 502, map[string]any{"error": err.Error(), "output": result})
			return
		}
		info, _ := client.Probe(r.Context())
		a.updateServerProbe(id, "online", info)
		_ = a.store.mutate(func(s *State) error {
			appendAudit(s, "server.bootstrap", id, "K3s 引导安装完成", nil)
			return nil
		})
		writeJSON(w, 200, map[string]any{"ok": true, "output": result, "info": info})
	default:
		writeJSON(w, 404, map[string]string{"error": "未知操作"})
	}
}

func (a *API) updateServerProbe(id, status string, info RemoteInfo) {
	_ = a.store.mutate(func(s *State) error {
		for i := range s.Servers {
			if s.Servers[i].ID != id {
				continue
			}
			s.Servers[i].Status = status
			s.Servers[i].LastSeenAt = time.Now()
			if info.K3sVersion != "" {
				s.Servers[i].K3sVersion = info.K3sVersion
			}
			if info.CPU > 0 {
				s.Servers[i].CPU = info.CPU
			}
			if info.MemoryMB > 0 {
				s.Servers[i].MemoryMB = info.MemoryMB
			}
			if info.DiskGB > 0 {
				s.Servers[i].DiskGB = info.DiskGB
			}
			if info.HostKeyFingerprint != "" {
				s.Servers[i].HostKeyFingerprint = info.HostKeyFingerprint
			}
		}
		appendAudit(s, "server.probe", id, "服务器连接检测："+status, nil)
		return nil
	})
}

func (a *API) apps(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items := a.store.Snapshot().Apps
		volumes, verified := a.appVolumes(r.Context())
		views := make([]AppView, 0, len(items))
		for _, item := range items {
			view := AppView{App: redactApp(item), DeploymentName: appDeploymentName(item), VolumeVerified: verified}
			if volume, ok := volumeFor(volumes, item, view.DeploymentName); ok {
				view.VolumeName, view.VolumeMount = volume.ClaimName, volume.MountPath
			}
			views = append(views, view)
		}
		writeJSON(w, 200, views)
	case http.MethodPost:
		var input App
		if err := decodeJSON(r, &input); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		input.Name = strings.TrimSpace(input.Name)
		if input.Name == "" || input.ServerID == "" {
			writeJSON(w, 400, map[string]string{"error": "应用名称和服务器不能为空"})
			return
		}
		if input.SourceType == "" {
			input.SourceType = "git"
		}
		input.AutoDeploy = true
		if input.Branch == "" {
			input.Branch = "main"
		}
		if input.BuildType == "" {
			input.BuildType = "auto"
		}
		if input.Port == 0 {
			input.Port = 8080
		}
		if err := a.encryptVariables(&input); err != nil {
			writeJSON(w, 500, map[string]string{"error": "无法加密环境变量"})
			return
		}
		now := time.Now()
		input.ID, input.Status, input.CreatedAt, input.UpdatedAt = newID("app"), "draft", now, now
		err := a.store.mutate(func(s *State) error {
			s.Apps = append(s.Apps, input)
			appendAudit(s, "app.create", input.ID, "已创建应用 "+input.Name, nil)
			return nil
		})
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 201, redactApp(input))
	default:
		writeJSON(w, 405, map[string]string{"error": "method not allowed"})
	}
}

func safeArchiveName(name string) (string, bool) {
	name = filepath.Base(strings.TrimSpace(name))
	lower := strings.ToLower(name)
	valid := strings.HasSuffix(lower, ".zip") || strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz")
	return name, valid && name != "." && name != ""
}

func copyMultipartFile(dst string, src multipart.File) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return err
	}
	tmp := dst + ".part"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, src)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(tmp)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return closeErr
	}
	return os.Rename(tmp, dst)
}

func (a *API) appUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 512<<20)
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		writeJSON(w, 400, map[string]string{"error": "无法读取上传内容，文件最大 512 MB"})
		return
	}
	name, serverID, buildType := strings.TrimSpace(r.FormValue("name")), strings.TrimSpace(r.FormValue("serverId")), strings.TrimSpace(r.FormValue("buildType"))
	if name == "" || serverID == "" {
		writeJSON(w, 400, map[string]string{"error": "应用名称和服务器不能为空"})
		return
	}
	serverExists := false
	for _, server := range a.store.Snapshot().Servers {
		if server.ID == serverID {
			serverExists = true
			break
		}
	}
	if !serverExists {
		writeJSON(w, 400, map[string]string{"error": "目标服务器不存在"})
		return
	}
	file, header, err := r.FormFile("archive")
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "请选择源码压缩包"})
		return
	}
	defer file.Close()
	archiveName, ok := safeArchiveName(header.Filename)
	if !ok {
		writeJSON(w, 400, map[string]string{"error": "只支持 .zip、.tar.gz 或 .tgz 源码包"})
		return
	}
	if buildType == "" {
		buildType = "auto"
	}
	now, id := time.Now(), newID("app")
	uploadPath := filepath.Join(a.dataDir, "uploads", id, archiveName)
	if err := copyMultipartFile(uploadPath, file); err != nil {
		writeJSON(w, 500, map[string]string{"error": "保存源码包失败"})
		return
	}
	port, _ := strconv.Atoi(r.FormValue("port"))
	if port == 0 {
		port = 8080
	}
	app := App{ID: id, Name: name, ServerID: serverID, SourceType: "upload", BuildType: buildType, Status: "uploaded", ArchiveName: archiveName, UploadPath: uploadPath, Port: port, AutoDeploy: true, CreatedAt: now, UpdatedAt: now}
	if host := strings.TrimSpace(r.FormValue("domain")); host != "" {
		app.Domains = []Domain{{Host: host, HTTPS: true, Status: "pending", TargetPort: port}}
	}
	app.Variables = parseEnvText(r.FormValue("envText"))
	if err := a.encryptVariables(&app); err != nil {
		_ = os.RemoveAll(filepath.Dir(uploadPath))
		writeJSON(w, 500, map[string]string{"error": "无法加密环境变量"})
		return
	}
	if err := a.store.mutate(func(s *State) error {
		s.Apps = append(s.Apps, app)
		appendAudit(s, "app.upload", app.ID, "已上传本地源码 "+archiveName, map[string]any{"size": header.Size})
		return nil
	}); err != nil {
		_ = os.RemoveAll(filepath.Dir(uploadPath))
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 201, app)
}

func redactApp(app App) App {
	// App contains slice fields. A struct copy alone still shares their backing
	// arrays with the state store, so redacting the response could overwrite
	// the encrypted values kept in memory. Clone before masking anything.
	app.Variables = append([]Variable(nil), app.Variables...)
	app.Domains = append([]Domain(nil), app.Domains...)
	app.ProxyRoutes = append([]ProxyRoute(nil), app.ProxyRoutes...)
	for i := range app.ProxyRoutes {
		app.ProxyRoutes[i].RequestHeaders = append([]ProxyHeader(nil), app.ProxyRoutes[i].RequestHeaders...)
	}
	for i := range app.Variables {
		if app.Variables[i].Secret {
			app.Variables[i].Value = "••••••••"
		}
		app.Variables[i].EncryptedValue = ""
	}
	if len(app.DeployLog) > 4000 {
		app.DeployLog = app.DeployLog[len(app.DeployLog)-4000:]
	}
	return app
}

func parseEnvText(input string) []Variable {
	items := []Variable{}
	for _, line := range strings.Split(input, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		items = append(items, Variable{Key: strings.TrimSpace(key), Value: strings.TrimSpace(value), Secret: true})
	}
	return items
}

func (a *API) encryptVariables(app *App) error {
	for i := range app.Variables {
		app.Variables[i].Key = strings.TrimSpace(app.Variables[i].Key)
		if app.Variables[i].Key == "" {
			continue
		}
		ciphertext, err := a.secrets.Encrypt([]byte(app.Variables[i].Value))
		if err != nil {
			return err
		}
		app.Variables[i].EncryptedValue, app.Variables[i].Value, app.Variables[i].Secret = ciphertext, "", true
	}
	return nil
}

func (a *API) databases(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items := a.store.Snapshot().Databases
		for i := range items {
			items[i].PasswordCipher = ""
			for j := range items[i].Backups {
				items[i].Backups[j].RemotePath = ""
			}
		}
		writeJSON(w, 200, items)
	case http.MethodPost:
		var input Database
		if err := decodeJSON(r, &input); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		if input.Name == "" || input.ServerID == "" {
			writeJSON(w, 400, map[string]string{"error": "数据库名称和服务器不能为空"})
			return
		}
		if input.Engine == "" {
			input.Engine = "postgresql"
		}
		if input.Version == "" {
			input.Version = "16"
		}
		if input.StorageGB == 0 {
			input.StorageGB = 10
		}
		input.ID, input.Status, input.CreatedAt = newID("db"), "pending", time.Now()
		err := a.store.mutate(func(s *State) error {
			s.Databases = append(s.Databases, input)
			appendAudit(s, "database.create", input.ID, "已创建数据库任务 "+input.Name, nil)
			return nil
		})
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 201, input)
	default:
		writeJSON(w, 405, map[string]string{"error": "method not allowed"})
	}
}

func appendAudit(s *State, action, resource, message string, meta map[string]any) {
	s.Audit = append(s.Audit, AuditEvent{ID: newID("evt"), Action: action, Resource: resource, Message: message, Metadata: meta, CreatedAt: time.Now()})
	if len(s.Audit) > 1000 {
		s.Audit = s.Audit[len(s.Audit)-1000:]
	}
}

// detachCancellation 让请求的处理过程不随客户端断开而中断。
//
// 面板一般挂在 Cloudflare 后面，而 CF 对单次请求有约 100 秒的等待上限：
// 镜像构建动辄 5–10 分钟，一到点 CF 就掐断连接，Go 里的 r.Context() 随之取消，
// 正在执行的远程构建被一起杀掉，界面只剩一句「部署失败: context canceled」。
// 把上下文与客户端连接解绑之后，构建照常跑完、状态照常落盘；
// 前端每 3 秒轮询一次应用状态，刷新就能看到最新进度。
//
// 面板没有流式响应（无 SSE / 无 Flush），解绑不会造成长连接泄漏。
func detachCancellation(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithoutCancel(r.Context())))
	})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "已阻止跨站请求"})
				return
			}
			if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
				parsed, err := url.Parse(origin)
				if err != nil || !strings.EqualFold(parsed.Host, r.Host) {
					writeJSON(w, http.StatusForbidden, map[string]string{"error": "请求来源无效"})
					return
				}
			}
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self'; img-src 'self' data:; connect-src 'self'")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		} else if r.URL.Path == "/" || strings.HasSuffix(r.URL.Path, ".html") || strings.HasSuffix(r.URL.Path, ".js") || strings.HasSuffix(r.URL.Path, ".css") {
			// The panel is an embedded control plane UI. Never let a browser or CDN
			// keep an old frontend after the server binary has been upgraded.
			w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
			w.Header().Set("Pragma", "no-cache")
			w.Header().Set("Expires", "0")
		}
		if requestIsHTTPS(r) {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

func envDuration(name string, fallback time.Duration) time.Duration {
	v := os.Getenv(name)
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return fallback
	}
	return d
}

func main() {
	password := os.Getenv("MINIPAAS_ADMIN_PASSWORD")
	if passwordFile := strings.TrimSpace(os.Getenv("MINIPAAS_ADMIN_PASSWORD_FILE")); password == "" && passwordFile != "" {
		if value, readErr := os.ReadFile(passwordFile); readErr == nil {
			password = strings.TrimSpace(string(value))
		}
	}
	if password == "" {
		log.Fatal("必须设置 MINIPAAS_ADMIN_PASSWORD 或 MINIPAAS_ADMIN_PASSWORD_FILE")
	}
	dataDir := os.Getenv("MINIPAAS_DATA_DIR")
	if dataDir == "" {
		dataDir = "data"
	}
	store, err := OpenStore(filepath.Join(dataDir, "state.json"))
	if err != nil {
		log.Fatal(err)
	}
	secretBox, err := OpenSecretBox(filepath.Join(dataDir, "master.key"))
	if err != nil {
		log.Fatal(err)
	}
	passwordHash := sha256.Sum256([]byte(password))
	if saved, readErr := os.ReadFile(filepath.Join(dataDir, "admin-password.sha256")); readErr == nil {
		if decoded, decodeErr := hex.DecodeString(strings.TrimSpace(string(saved))); decodeErr == nil && len(decoded) == sha256.Size {
			copy(passwordHash[:], decoded)
		}
	}
	api := &API{store: store, password: passwordHash, sessions: map[string]session{}, sessionTTL: envDuration("MINIPAAS_SESSION_TTL", 24*time.Hour), loginFailures: map[string]loginFailure{}, secrets: secretBox, dataDir: dataDir, setupJobs: map[string]*SetupJob{}, recoveryJobs: map[string]*RecoveryJob{}, activeDeploys: map[string]string{}, maintenance: openMaintenanceStore(dataDir)}
	api.ensureRoutingDefaults()
	api.loadSessions()

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/login", api.login)
	mux.Handle("POST /api/logout", api.auth(http.HandlerFunc(api.logout)))
	mux.Handle("POST /api/account/password", api.auth(http.HandlerFunc(api.changePassword)))
	mux.Handle("GET /api/account/sessions", api.auth(http.HandlerFunc(api.accountSessions)))
	mux.Handle("DELETE /api/account/sessions/{id}", api.auth(http.HandlerFunc(api.accountSessions)))
	mux.Handle("GET /api/dashboard", api.auth(http.HandlerFunc(api.dashboard)))
	mux.Handle("GET /api/audit", api.auth(http.HandlerFunc(api.auditLog)))
	mux.Handle("DELETE /api/audit", api.auth(http.HandlerFunc(api.auditLog)))
	mux.Handle("GET /api/recovery/packages", api.auth(http.HandlerFunc(api.recoveryPackages)))
	mux.Handle("POST /api/recovery/upload", api.auth(http.HandlerFunc(api.recoveryUpload)))
	mux.Handle("POST /api/recovery/packages/{id}/verify", api.auth(http.HandlerFunc(api.recoveryVerify)))
	mux.Handle("POST /api/recovery/jobs", api.auth(http.HandlerFunc(api.recoveryStart)))
	mux.Handle("GET /api/recovery/jobs/{id}", api.auth(http.HandlerFunc(api.recoveryStatus)))
	mux.Handle("GET /api/maintenance", api.auth(http.HandlerFunc(api.maintenanceSnapshot)))
	mux.Handle("PUT /api/maintenance", api.auth(http.HandlerFunc(api.maintenanceUpdate)))
	mux.Handle("POST /api/maintenance/run", api.auth(http.HandlerFunc(api.maintenanceRun)))
	mux.Handle("GET /api/monitoring", api.auth(http.HandlerFunc(api.monitoring)))
	mux.Handle("/api/servers", api.auth(http.HandlerFunc(api.servers)))
	mux.Handle("POST /api/servers/{id}/{action}", api.auth(http.HandlerFunc(api.serverAction)))
	mux.Handle("GET /api/servers/{id}/environment", api.auth(http.HandlerFunc(api.serverEnvironment)))
	mux.Handle("POST /api/servers/{id}/environment-install", api.auth(http.HandlerFunc(api.serverEnvironmentInstall)))
	mux.Handle("GET /api/setup-jobs/{id}", api.auth(http.HandlerFunc(api.setupJobStatus)))
	mux.Handle("POST /api/servers/{id}/adopt", api.auth(http.HandlerFunc(api.adoptExisting)))
	mux.Handle("PUT /api/servers/{id}", api.auth(http.HandlerFunc(api.serverUpdate)))
	mux.Handle("DELETE /api/servers/{id}", api.auth(http.HandlerFunc(api.serverDelete)))
	mux.Handle("/api/apps", api.auth(http.HandlerFunc(api.apps)))
	mux.Handle("POST /api/apps/upload", api.auth(http.HandlerFunc(api.appUpload)))
	mux.Handle("POST /api/apps/{id}/deploy", api.auth(http.HandlerFunc(api.appDeploy)))
	mux.Handle("POST /api/apps/{id}/runtime/{action}", api.auth(http.HandlerFunc(api.appRuntimeControl)))
	mux.Handle("GET /api/apps/{id}/history", api.auth(http.HandlerFunc(api.appHistory)))
	mux.Handle("POST /api/apps/{id}/rollback", api.auth(http.HandlerFunc(api.appRollback)))
	mux.Handle("GET /api/apps/{id}/runtime-logs", api.auth(http.HandlerFunc(api.appRuntimeLogs)))
	mux.Handle("GET /api/apps/{id}/domain-health", api.auth(http.HandlerFunc(api.appDomainHealth)))
	mux.Handle("GET /api/apps/{id}/proxy-routes", api.auth(http.HandlerFunc(api.appProxyRoutes)))
	mux.Handle("PUT /api/apps/{id}/proxy-routes", api.auth(http.HandlerFunc(api.appProxyRoutes)))
	mux.Handle("POST /api/apps/{id}/proxy-routes/health", api.auth(http.HandlerFunc(api.appProxyRouteHealth)))
	mux.Handle("GET /api/apps/{id}/proxy-routes/export", api.auth(http.HandlerFunc(api.appProxyRouteExport)))
	mux.Handle("POST /api/apps/{id}/proxy-routes/restore", api.auth(http.HandlerFunc(api.appProxyRouteRestore)))
	mux.Handle("GET /api/apps/{id}/variables", api.auth(http.HandlerFunc(api.appVariables)))
	mux.Handle("POST /api/apps/{id}/promote", api.auth(http.HandlerFunc(api.promoteAdoptedApp)))
	mux.Handle("PUT /api/apps/{id}/config", api.auth(http.HandlerFunc(api.appConfig)))
	mux.Handle("PUT /api/apps/{id}/adopted-domains", api.auth(http.HandlerFunc(api.adoptedDomainsUpdate)))
	mux.Handle("DELETE /api/apps/{id}", api.auth(http.HandlerFunc(api.appDelete)))
	mux.Handle("/api/databases", api.auth(http.HandlerFunc(api.databases)))
	mux.Handle("POST /api/databases/{id}/provision", api.auth(http.HandlerFunc(api.databaseProvision)))
	mux.Handle("POST /api/databases/{id}/runtime/{action}", api.auth(http.HandlerFunc(api.databaseRuntimeControl)))
	mux.Handle("GET /api/databases/{id}/details", api.auth(http.HandlerFunc(api.databaseDetails)))
	mux.Handle("PUT /api/databases/{id}/name", api.auth(http.HandlerFunc(api.databaseRename)))
	mux.Handle("GET /api/databases/{id}/backups", api.auth(http.HandlerFunc(api.databaseBackups)))
	mux.Handle("POST /api/databases/{id}/backups", api.auth(http.HandlerFunc(api.databaseBackupCreate)))
	mux.Handle("GET /api/databases/{id}/backups/{backupId}/download", api.auth(http.HandlerFunc(api.databaseBackupDownload)))
	mux.Handle("POST /api/databases/{id}/backups/{backupId}/restore", api.auth(http.HandlerFunc(api.databaseBackupRestore)))
	mux.Handle("PUT /api/databases/{id}", api.auth(http.HandlerFunc(api.databaseUpdate)))
	mux.Handle("DELETE /api/databases/{id}", api.auth(http.HandlerFunc(api.databaseDelete)))
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, map[string]string{"status": "ok"}) })

	assets, err := fs.Sub(webFiles, "web")
	if err != nil {
		log.Fatal(err)
	}
	mux.Handle("/", http.FileServer(http.FS(assets)))

	listen := os.Getenv("MINIPAAS_LISTEN")
	if listen == "" {
		listen = "127.0.0.1:9080"
	}
	server := &http.Server{Addr: listen, Handler: securityHeaders(detachCancellation(mux)), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 20 * time.Minute, WriteTimeout: 20 * time.Minute, IdleTimeout: 120 * time.Second, MaxHeaderBytes: 1 << 20}
	go api.runGitAutoDeploy()
	go api.runCaddyReconciler()
	go api.runAutoMaintenance()
	log.Printf("MiniPaaS listening on http://%s", listen)
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

var _ = strconv.Itoa
