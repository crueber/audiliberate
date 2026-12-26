package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"audiliberate/internal/audible"
	"audiliberate/internal/pipeline"
	"audiliberate/internal/store"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// AppState is the UI's top-level state.
type AppState struct {
	DBPath              string      `json:"dbPath"`
	AuthOK              bool        `json:"authOk"`
	AuthName            string      `json:"authName"`
	Marketplace         string      `json:"marketplace"`
	LibraryDir          string      `json:"libraryDir"`
	WorkDir             string      `json:"workDir"`
	Prefer              string      `json:"prefer"`
	Naming              string      `json:"naming"`
	KeepSource          bool        `json:"keepSource"`
	RecentLimit         int         `json:"recentLimit"`
	Running             bool        `json:"running"`
	ActiveStage         string      `json:"activeStage"`
	BookCount           int         `json:"bookCount"`
	LastSync            string      `json:"lastSync"`
	FullSynced          bool        `json:"fullSynced"`
	LastFullSync        string      `json:"lastFullSync,omitempty"`
	Logs                []string    `json:"logs"`
	LastError           string      `json:"lastError"`
	FirstRun            bool        `json:"firstRun"`
	InAppLoginSupported bool        `json:"inAppLoginSupported"`
	CheckUpdates        bool        `json:"checkUpdates"`
	Update              *UpdateInfo `json:"update,omitempty"`
	Notice              string      `json:"notice"`
}

// BookRow is one book in the UI.
type BookRow struct {
	ASIN             string  `json:"asin"`
	Title            string  `json:"title"`
	Author           string  `json:"author"`
	Narrator         string  `json:"narrator,omitempty"`
	Series           string  `json:"series,omitempty"`
	RuntimeMin       int     `json:"runtimeMin"`
	PurchaseDate     string  `json:"purchaseDate,omitempty"`
	DateAdded        string  `json:"dateAdded,omitempty"`
	CoverURL         string  `json:"coverUrl,omitempty"`
	Delivery         string  `json:"delivery"`
	Status           string  `json:"status"`
	StagedSourcePath string  `json:"stagedSourcePath,omitempty"`
	StagedM4BPath    string  `json:"stagedM4BPath,omitempty"`
	OutputPath       string  `json:"outputPath,omitempty"`
	Error            string  `json:"error,omitempty"`
	Duration         float64 `json:"duration,omitempty"`
	Chapters         int     `json:"chapters,omitempty"`
	Bytes            int64   `json:"bytes,omitempty"`
	HasCover         bool    `json:"hasCover,omitempty"`
	HasPDF           bool    `json:"hasPdf,omitempty"`
	OutputPDFPath    string  `json:"outputPdfPath,omitempty"`
}

// StageSummary is emitted when a Download, Convert, or Move stage finishes.
type StageSummary struct {
	Stage   string `json:"stage"`
	Done    int    `json:"done"`
	Skipped int    `json:"skipped"`
	Failed  int    `json:"failed"`
	Error   string `json:"error,omitempty"`
}

// AppService is bound to the frontend.
type AppService struct {
	mu               sync.Mutex
	cfg              Config
	db               *store.Store
	auth             *audible.Auth
	login            *audible.LoginSession
	authActive       bool
	authCancel       context.CancelFunc
	openAuthWin      func(ctx context.Context, cfg authWindowConfig) (string, error)
	cancel           context.CancelFunc
	running          bool
	syncing          bool
	activeStage      string
	logs             []string
	lastErr          string
	notices          []string
	updateInfo       *UpdateInfo
	updateCancel     context.CancelFunc
	updating         bool
	checkUpdateFn    func(ctx context.Context, currentVersion string) UpdateInfo
	openReleaseURLFn func(rawURL string) error
	installUpdateFn  func(ctx context.Context, info UpdateInfo, onProgress func(UpdateProgress)) error
	quitAppFn        func()
	onStageDone      func(StageSummary)
}

func NewAppService(cfg Config) *AppService {
	s := &AppService{
		cfg:              cfg,
		openAuthWin:      openAuthWindow,
		checkUpdateFn:    checkForLatestRelease,
		openReleaseURLFn: openBrowserURL,
		installUpdateFn:  installReleaseUpdate,
		quitAppFn:        quitDesktopApp,
	}
	s.notices = append(s.notices, cfg.Warnings...)
	s.notices = append(s.notices, cfg.ensureDirs()...)

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		s.lastErr = err.Error()
		s.notices = append(s.notices, "Audiliberate can't open its database at "+cfg.DBPath+" ("+shortError(err)+"). Check that the folder is writable.")
	} else {
		s.db = st
	}
	s.reloadAuth()
	return s
}

func firstRunRequired(dbOpen, hasAuth bool) bool {
	return dbOpen && !hasAuth
}

func (s *AppService) reloadAuth() {
	if s.db == nil {
		s.auth = nil
		return
	}
	if !s.db.HasAuth() {
		s.auth = nil
		return
	}
	a, err := s.db.Auth()
	if err != nil {
		s.auth = nil
		s.lastErr = err.Error()
		return
	}
	s.auth = a
	s.lastErr = ""
}

// State returns config + DB/auth status + recent log.
func (s *AppService) State() AppState {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadAuth()
	recentLimit := s.cfg.RecentLimit
	if recentLimit <= 0 {
		recentLimit = defaultRecentLimit
	}
	st := AppState{
		DBPath:              s.cfg.DBPath,
		AuthOK:              s.auth != nil,
		Marketplace:         s.cfg.Marketplace,
		LibraryDir:          s.cfg.LibraryDir,
		WorkDir:             s.cfg.WorkDir,
		Prefer:              s.cfg.Prefer,
		Naming:              s.cfg.Naming,
		KeepSource:          s.cfg.KeepSource,
		RecentLimit:         recentLimit,
		Running:             s.running,
		ActiveStage:         s.activeStage,
		LastError:           s.lastErr,
		FirstRun:            firstRunRequired(s.db != nil, s.auth != nil),
		InAppLoginSupported: authWindowSupported(),
		CheckUpdates:        s.cfg.checkUpdatesEnabled(),
		Notice:              strings.Join(s.notices, " "),
	}
	if s.updateInfo != nil {
		cp := *s.updateInfo
		st.Update = &cp
	}
	if s.db != nil {
		st.BookCount = s.db.CountLibraryBooks()
		st.LastSync = s.db.GetMeta("last_library_sync")
		st.LastFullSync = s.db.GetMeta("last_full_sync")
		st.FullSynced = st.LastFullSync != ""
	}
	if s.auth != nil {
		st.AuthName = s.auth.File.CustomerInfo.Name
		if st.AuthName == "" {
			st.AuthName = s.auth.File.DeviceInfo.DeviceName
		}
	}
	if len(s.logs) > 400 {
		st.Logs = append([]string(nil), s.logs[len(s.logs)-400:]...)
	} else {
		st.Logs = append([]string(nil), s.logs...)
	}
	return st
}

// ImportAuth imports an audible-cli auth file into the database.
func (s *AppService) ImportAuth(path, marketplace string) (string, error) {
	s.mu.Lock()
	db := s.db
	if marketplace == "" {
		marketplace = s.cfg.Marketplace
	}
	s.mu.Unlock()
	if db == nil {
		return "", fmt.Errorf("database not open")
	}
	if err := db.ImportAuthFile(path, marketplace); err != nil {
		return "", err
	}
	s.mu.Lock()
	s.reloadAuth()
	auth := s.auth
	s.mu.Unlock()
	if auth == nil {
		return "", fmt.Errorf("auth imported but could not be loaded")
	}
	return auth.File.CustomerInfo.Name, nil
}

// ChooseAuthFile opens a file picker for audible.json.
func (s *AppService) ChooseAuthFile() (string, error) {
	path, err := application.Get().Dialog.OpenFile().
		SetTitle("Select audible.json").
		AddFilter("JSON", "*.json").
		PromptForSingleSelection()
	if err != nil || path == "" {
		return "", err
	}
	return path, nil
}

// ChooseLibraryDir opens a native directory picker for the destination library folder.
func (s *AppService) ChooseLibraryDir() (string, error) {
	path, err := application.Get().Dialog.OpenFile().
		CanChooseDirectories(true).
		CanChooseFiles(false).
		SetTitle("Select destination audiobooks folder").
		PromptForSingleSelection()
	if err != nil || path == "" {
		return "", err
	}
	s.mu.Lock()
	if err := validateDirs(path, s.cfg.WorkDir); err != nil {
		s.mu.Unlock()
		return "", err
	}
	s.cfg.LibraryDir = path
	s.refreshNoticesLocked()
	s.mu.Unlock()
	return path, s.saveConfig()
}

// ChooseWorkDir opens a native directory picker for the staging folder.
func (s *AppService) ChooseWorkDir() (string, error) {
	path, err := application.Get().Dialog.OpenFile().
		CanChooseDirectories(true).
		CanChooseFiles(false).
		SetTitle("Select staging folder").
		PromptForSingleSelection()
	if err != nil || path == "" {
		return "", err
	}
	s.mu.Lock()
	if err := validateDirs(s.cfg.LibraryDir, path); err != nil {
		s.mu.Unlock()
		return "", err
	}
	s.cfg.WorkDir = path
	s.cfg.StatePath = filepath.Join(path, "state.json")
	s.refreshNoticesLocked()
	s.mu.Unlock()
	return path, s.saveConfig()
}

func (s *AppService) refreshNoticesLocked() {
	notices := append([]string(nil), s.cfg.Warnings...)
	notices = append(notices, s.cfg.ensureDirs()...)
	s.notices = notices
}

func subpathContained(base, target string) bool {
	if base == "" || target == "" {
		return false
	}
	baseAbs, err1 := filepath.Abs(filepath.Clean(base))
	targetAbs, err2 := filepath.Abs(filepath.Clean(target))
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(baseAbs, targetAbs)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func validateDirs(libraryDir, workDir string) error {
	if workDir != "" {
		workAbs, err := filepath.Abs(filepath.Clean(workDir))
		if err != nil {
			return fmt.Errorf("invalid staging folder: %w", err)
		}
		if workAbs == filepath.Dir(workAbs) {
			return fmt.Errorf("staging folder cannot be the filesystem root")
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" && workAbs == filepath.Clean(home) {
			return fmt.Errorf("staging folder cannot be your home folder")
		}
		if libraryDir != "" {
			libAbs, err := filepath.Abs(filepath.Clean(libraryDir))
			if err != nil {
				return fmt.Errorf("invalid destination folder: %w", err)
			}
			if workAbs == libAbs || subpathContained(workAbs, libAbs) {
				return fmt.Errorf("staging folder cannot be the same as or contain the destination folder")
			}
		}
	}
	return nil
}

// SaveSettings persists paths and preferences.
func (s *AppService) SaveSettings(libraryDir, workDir, prefer, marketplace, naming string, keepSource, checkUpdates bool) error {
	s.mu.Lock()
	nextLib := s.cfg.LibraryDir
	if libraryDir != "" {
		nextLib = libraryDir
	}
	nextWork := s.cfg.WorkDir
	if workDir != "" {
		nextWork = workDir
	}
	if err := validateDirs(nextLib, nextWork); err != nil {
		s.mu.Unlock()
		return err
	}
	s.cfg.LibraryDir = nextLib
	s.cfg.WorkDir = nextWork
	if prefer != "" {
		s.cfg.Prefer = prefer
	}
	s.cfg.Marketplace = normalizeMarketplace(marketplace)
	s.cfg.Naming = strings.TrimSpace(naming)
	s.cfg.KeepSource = keepSource
	s.cfg.CheckUpdates = boolPtr(checkUpdates)
	s.cfg.StatePath = filepath.Join(s.cfg.WorkDir, "state.json")
	s.refreshNoticesLocked()
	s.mu.Unlock()
	return s.saveConfig()
}

// PreviewNaming returns an example destination path for the Settings preview.
func (s *AppService) PreviewNaming(author, title, series, seriesPart, naming string) string {
	cfg := s.configSnapshot()
	if author == "" {
		author = "Jane Author"
	}
	if title == "" {
		title = "The Great Audiobook"
	}
	tmpl := strings.TrimSpace(naming)
	if tmpl == "" {
		tmpl = pipeline.DefaultNaming
	}
	rel := pipeline.RenderNaming(tmpl, map[string]string{
		"author":      author,
		"title":       title,
		"parentTitle": title,
		"asin":        "B000EXAMPLE",
		"series":      series,
		"seriesPart":  seriesPart,
	})
	full := filepath.Join(cfg.LibraryDir, rel)
	if !subpathContained(cfg.LibraryDir, full) {
		return ""
	}
	return full
}

func (s *AppService) configSnapshot() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

func (s *AppService) saveConfig() error {
	cfg := s.configSnapshot()
	return cfg.save()
}

// IsRunning reports whether a stage is currently running.
func (s *AppService) IsRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

func (s *AppService) logf(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	s.mu.Lock()
	s.logs = append(s.logs, line)
	if len(s.logs) > 600 {
		s.logs = append([]string(nil), s.logs[len(s.logs)-600:]...)
	}
	s.mu.Unlock()
	emit("stage:log", line)
}

func (s *AppService) beginSync() (*store.Store, *audible.Auth, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.syncing {
		return nil, nil, nil, fmt.Errorf("a library sync is already in progress")
	}
	if s.db == nil || s.auth == nil {
		return nil, nil, nil, fmt.Errorf("no auth in database")
	}
	s.syncing = true
	done := func() {
		s.mu.Lock()
		s.syncing = false
		s.mu.Unlock()
	}
	return s.db, s.auth, done, nil
}

// SyncRecent fetches the most recently added books from Audible into SQLite.
func (s *AppService) SyncRecent() (store.SyncResult, error) {
	db, auth, done, err := s.beginSync()
	if err != nil {
		return store.SyncResult{}, err
	}
	defer done()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := db.SyncRecent(ctx, audible.New(auth), 50)
	if err != nil {
		return res, err
	}
	s.logf("sync recent: %d fetched, %d new", res.Fetched, res.New)
	return res, nil
}

// SyncAll fetches the full Audible library into SQLite.
func (s *AppService) SyncAll() (store.SyncResult, error) {
	db, auth, done, err := s.beginSync()
	if err != nil {
		return store.SyncResult{}, err
	}
	defer done()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	res, err := db.Sync(ctx, audible.New(auth), true)
	if err != nil {
		return res, err
	}
	s.logf("full sync: %d fetched, %d new", res.Fetched, res.New)
	return res, nil
}

// Reconcile links existing .m4b files in LibraryDir to DB records.
func (s *AppService) Reconcile() (store.ReconcileResult, error) {
	cfg := s.configSnapshot()
	if s.db == nil {
		return store.ReconcileResult{}, fmt.Errorf("database not open")
	}
	res, err := s.db.Reconcile(cfg.LibraryDir)
	if err != nil {
		return res, err
	}
	s.logf("reconcile: %d scanned, %d linked, %d unmatched, %d missing",
		res.Scanned, res.Linked, res.Unmatched, res.Missing)
	return res, nil
}

// StartLogin creates a PKCE session and returns the Amazon URL.
func (s *AppService) StartLogin(marketplace string) (string, error) {
	if marketplace == "" {
		marketplace = s.configSnapshot().Marketplace
	}
	if marketplace == "" {
		marketplace = defaultMarketplace
	}
	sess, err := audible.NewLoginSession(marketplace, false)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.login = sess
	s.mu.Unlock()
	return sess.URL, nil
}

const maplandingHint = " After you sign in, the browser stops on an amazon.com/ap/maplanding address: copy the whole address-bar URL and paste it here."

func normalizeMaplanding(raw string) (string, error) {
	text := strings.TrimSpace(raw)
	text = strings.Trim(text, "\"'<>")
	text = strings.Join(strings.Fields(text), "")
	if text == "" {
		return "", fmt.Errorf("Paste the address-bar URL from the Amazon page first.%s", maplandingHint)
	}
	u, err := url.Parse(text)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || !audible.IsTrustedAudibleHost(u.Hostname()) {
		return "", fmt.Errorf("That doesn't look like the Amazon sign-in page.%s", maplandingHint)
	}
	if !strings.Contains(strings.ToLower(u.Path), "maplanding") {
		return "", fmt.Errorf("That doesn't look like the Amazon sign-in page.%s", maplandingHint)
	}
	code, err := audible.AuthorizationCode(text)
	if err != nil || code == "" {
		return "", fmt.Errorf("That sign-in link has expired or was already used. Choose Start over, sign in again, and paste the new URL.")
	}
	return code, nil
}

// SignInInApp opens an isolated ephemeral in-app Amazon sign-in window,
// intercepts the OAuth maplanding redirect automatically, and stores the
// registered Audible credentials in SQLite.
func (s *AppService) SignInInApp(marketplace string) (string, error) {
	if marketplace == "" {
		marketplace = s.configSnapshot().Marketplace
	}
	if marketplace == "" {
		marketplace = defaultMarketplace
	}
	sess, err := audible.NewLoginSession(marketplace, false)
	if err != nil {
		return "", err
	}
	mp := audible.Marketplaces[sess.Marketplace]
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)

	s.mu.Lock()
	if s.authActive {
		s.mu.Unlock()
		cancel()
		return "", fmt.Errorf("A sign-in window is already open.")
	}
	openFn := s.openAuthWin
	if openFn == nil {
		openFn = openAuthWindow
	}
	s.authActive = true
	s.login = sess
	s.authCancel = cancel
	s.mu.Unlock()

	defer func() {
		cancel()
		s.mu.Lock()
		s.authActive = false
		s.authCancel = nil
		if s.login == sess {
			s.login = nil
		}
		s.mu.Unlock()
	}()

	callbackURL, err := openFn(ctx, authWindowConfig{
		URL:               sess.URL,
		Title:             "Sign in to Audible — Amazon",
		MarketplaceDomain: mp.Domain,
	})
	if err != nil {
		if errors.Is(err, errAuthWindowCancelled) || errors.Is(err, context.Canceled) {
			return "", fmt.Errorf("Sign-in cancelled.")
		}
		return "", err
	}
	return s.completeLoginSession(ctx, sess, callbackURL)
}

// CancelLogin closes any active in-app sign-in window and clears pending state.
func (s *AppService) CancelLogin() error {
	s.mu.Lock()
	cancel := s.authCancel
	s.login = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

// FinishLogin registers the device and stores it in the database.
func (s *AppService) FinishLogin(responseURL, marketplace string) (string, error) {
	s.mu.Lock()
	sess := s.login
	s.mu.Unlock()
	if sess == nil {
		return "", fmt.Errorf("The sign-in session ended. Choose Sign in again to get a fresh Amazon link.")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return s.completeLoginSession(ctx, sess, responseURL)
}

func (s *AppService) completeLoginSession(ctx context.Context, sess *audible.LoginSession, responseURL string) (string, error) {
	code, err := normalizeMaplanding(responseURL)
	if err != nil {
		return "", err
	}
	af, err := audible.Register(ctx, sess, code)
	if err != nil {
		return "", fmt.Errorf("Amazon did not accept that sign-in: %v. Choose Start over and sign in again.", err)
	}
	mp := audible.Marketplaces[sess.Marketplace]
	if ab, err := audible.FetchActivationBytes(ctx, af, mp.Domain); err == nil {
		af.ActivationBytes = ab
	}
	if s.db == nil {
		return "", fmt.Errorf("database not open")
	}
	if err := s.db.SaveAuth(af, sess.Marketplace); err != nil {
		return "", err
	}
	s.mu.Lock()
	s.login = nil
	s.cfg.Marketplace = sess.Marketplace
	s.reloadAuth()
	s.mu.Unlock()
	_ = s.saveConfig()
	return af.CustomerInfo.Name, nil
}

// OpenURL opens a URL in the system browser.
func (s *AppService) OpenURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || !audible.IsTrustedAudibleHost(u.Hostname()) {
		return fmt.Errorf("refusing to open untrusted URL")
	}
	return openBrowserURL(u.String())
}

func openBrowserURL(rawURL string) error {
	app := application.Get()
	if app == nil {
		return fmt.Errorf("desktop application not initialized")
	}
	return app.Browser.OpenURL(rawURL)
}

// StartUpdateCheck checks GitHub Releases once in the background when enabled.
func (s *AppService) StartUpdateCheck() {
	if !s.configSnapshot().checkUpdatesEnabled() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), updateCheckTimeout)
	s.mu.Lock()
	prev := s.updateCancel
	s.updateCancel = cancel
	s.mu.Unlock()
	if prev != nil {
		prev()
	}

	go func() {
		defer cancel()
		info := s.checkForUpdates(ctx)
		if info.Available {
			s.logf("update available: %s (running %s)", info.LatestVersion, normalizeTagVersion(info.CurrentVersion))
		}
	}()
}

// CheckForUpdates queries GitHub Releases and returns whether a newer build exists.
func (s *AppService) CheckForUpdates() UpdateInfo {
	ctx, cancel := context.WithTimeout(context.Background(), updateCheckTimeout)
	defer cancel()
	return s.checkForUpdates(ctx)
}

func (s *AppService) checkForUpdates(ctx context.Context) UpdateInfo {
	s.mu.Lock()
	fn := s.checkUpdateFn
	s.mu.Unlock()
	if fn == nil {
		fn = checkForLatestRelease
	}

	info := fn(ctx, Version)
	s.mu.Lock()
	cp := info
	s.updateInfo = &cp
	s.mu.Unlock()
	emit("app:update", info)
	return info
}

// OpenReleaseURL opens a validated Audiliberate GitHub Releases page in the system browser.
func (s *AppService) OpenReleaseURL(rawURL string) error {
	target := strings.TrimSpace(rawURL)
	if target == "" {
		s.mu.Lock()
		if s.updateInfo != nil && isTrustedReleaseURL(s.updateInfo.ReleaseURL) {
			target = s.updateInfo.ReleaseURL
		}
		s.mu.Unlock()
		if target == "" {
			target = releasesPageURL
		}
	}
	if !isTrustedReleaseURL(target) {
		return fmt.Errorf("refusing to open untrusted release URL")
	}
	s.mu.Lock()
	fn := s.openReleaseURLFn
	s.mu.Unlock()
	if fn == nil {
		fn = openBrowserURL
	}
	return fn(target)
}

// InstallUpdate downloads the verified release asset for this OS/arch, installs
// it in place, and relaunches Audiliberate cleanly.
func (s *AppService) InstallUpdate() error {
	s.mu.Lock()
	if s.running || s.syncing {
		s.mu.Unlock()
		return fmt.Errorf("finish or stop the active operation before updating")
	}
	if s.updating {
		s.mu.Unlock()
		return fmt.Errorf("an update is already in progress")
	}
	if s.updateInfo == nil || !s.updateInfo.Available {
		s.mu.Unlock()
		return fmt.Errorf("no update available")
	}
	info := *s.updateInfo
	if !info.CanAutoUpdate {
		msg := info.AutoUpdateDisabled
		if msg == "" {
			msg = "automatic update is not available for this installation"
		}
		s.mu.Unlock()
		return fmt.Errorf("%s", msg)
	}
	installFn := s.installUpdateFn
	if installFn == nil {
		installFn = installReleaseUpdate
	}
	quitFn := s.quitAppFn
	if quitFn == nil {
		quitFn = quitDesktopApp
	}
	prevCancel := s.updateCancel
	ctx, cancel := context.WithTimeout(context.Background(), updateDownloadTimeout)
	s.updateCancel = cancel
	s.updating = true
	s.mu.Unlock()

	if prevCancel != nil {
		prevCancel()
	}

	s.logf("updating to %s (%s)…", info.LatestVersion, info.AssetName)
	err := installFn(ctx, info, func(p UpdateProgress) {
		emit("app:update-progress", p)
	})
	cancel()

	if err != nil {
		s.mu.Lock()
		s.updating = false
		s.updateCancel = nil
		s.mu.Unlock()
		s.logf("update failed: %v", err)
		emit("app:update-progress", UpdateProgress{Phase: "error", Message: err.Error()})
		return err
	}

	s.mu.Lock()
	s.updateCancel = nil
	s.mu.Unlock()
	s.logf("update installed (%s); restarting…", info.LatestVersion)
	emit("app:update-progress", UpdateProgress{Phase: "restarting", Message: "Restarting Audiliberate…"})
	go func() {
		time.Sleep(150 * time.Millisecond)
		quitFn()
	}()
	return nil
}

func quitDesktopApp() {
	if app := application.Get(); app != nil {
		app.Quit()
	}
}

// ListBooks returns non-podcast books ordered newest-added first, checking
// staged files on disk so UI status never claims a missing cache file is ready.
func (s *AppService) ListBooks(limit int, search string) ([]BookRow, error) {
	if s.db == nil {
		return nil, fmt.Errorf("database not open")
	}
	books, err := s.db.ListRecentBooks(limit, search)
	if err != nil {
		return nil, err
	}
	rows := make([]BookRow, 0, len(books))
	for _, b := range books {
		rows = append(rows, s.bookRowFromStore(b))
	}
	return rows, nil
}

func (s *AppService) bookRowFromStore(b store.Book) BookRow {
	status := b.Status
	if status == "" {
		status = store.StatusNew
	}
	switch status {
	case store.StatusDownloaded:
		if b.StagedSourcePath == "" || !fileExists(b.StagedSourcePath) {
			status = store.StatusNew
		}
	case store.StatusConverted:
		if b.StagedM4BPath == "" || !fileExists(b.StagedM4BPath) {
			if b.StagedSourcePath != "" && fileExists(b.StagedSourcePath) {
				status = store.StatusDownloaded
			} else {
				status = store.StatusNew
			}
		}
	}
	return BookRow{
		ASIN:             b.ASIN,
		Title:            b.Title,
		Author:           first(b.Authors),
		Narrator:         first(b.Narrators),
		Series:           formatSeries(b.SeriesTitle, b.SeriesSequence),
		RuntimeMin:       b.RuntimeMin,
		PurchaseDate:     b.PurchaseDate,
		DateAdded:        b.DateAdded,
		CoverURL:         b.CoverURL,
		Delivery:         b.DeliveryType,
		Status:           status,
		StagedSourcePath: b.StagedSourcePath,
		StagedM4BPath:    b.StagedM4BPath,
		OutputPath:       b.OutputPath,
		Error:            b.Error,
		Duration:         b.Duration,
		Chapters:         b.Chapters,
		Bytes:            b.OutputBytes,
		HasCover:         b.HasCover,
		HasPDF:           b.HasPDF || b.PDFURL != "" || b.StagedPDFPath != "",
		OutputPDFPath:    b.OutputPDFPath,
	}
}

func formatSeries(title, seq string) string {
	if title == "" {
		return ""
	}
	if seq == "" {
		return title
	}
	return title + " #" + seq
}

func fileExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && (fi.IsDir() || fi.Size() > 0)
}

// DownloadBooks runs Stage 1 (Download) asynchronously for the selected ASINs.
func (s *AppService) DownloadBooks(asins []string) error {
	return s.startStage("download", asins, "")
}

// ConvertBooks runs Stage 2 (Convert to M4B) asynchronously for the selected ASINs.
func (s *AppService) ConvertBooks(asins []string) error {
	return s.startStage("convert", asins, "")
}

// DownloadAndConvertBooks downloads (if not already staged on disk) and converts
// the selected books to staged .m4b files in a single stage run, reporting any
// download or conversion failures cleanly to the user.
func (s *AppService) DownloadAndConvertBooks(asins []string) error {
	return s.startStage("download_convert", asins, "")
}

// MoveBooks runs Stage 3 (Move into destDir/<Author>/<Book>/<Book>.m4b) asynchronously.
func (s *AppService) MoveBooks(asins []string, destDir string) error {
	destDir = strings.TrimSpace(destDir)
	return s.startStage("move", asins, destDir)
}

// ResetBooks clears staging files and pipeline status for the given ASINs so
// already-moved, failed, or partially processed books can be re-downloaded and
// re-converted cleanly. Existing files in the destination library folder are
// left untouched until replaced on Move.
func (s *AppService) ResetBooks(asins []string) (int, error) {
	if len(asins) == 0 {
		return 0, fmt.Errorf("select at least one book first")
	}
	s.mu.Lock()
	if s.running || s.syncing || s.updating {
		s.mu.Unlock()
		return 0, fmt.Errorf("finish or stop the active operation before resetting books")
	}
	if s.db == nil {
		s.mu.Unlock()
		return 0, fmt.Errorf("database not open")
	}
	db := s.db
	workDir := s.cfg.WorkDir
	s.mu.Unlock()

	seen := make(map[string]struct{}, len(asins))
	cleanASINs := make([]string, 0, len(asins))
	for _, raw := range asins {
		asin := strings.TrimSpace(raw)
		if asin == "" {
			continue
		}
		if !store.ValidASIN(asin) {
			return 0, fmt.Errorf("invalid ASIN %q", raw)
		}
		if _, ok := seen[asin]; ok {
			continue
		}
		seen[asin] = struct{}{}
		cleanASINs = append(cleanASINs, asin)
	}
	if len(cleanASINs) == 0 {
		return 0, fmt.Errorf("select at least one book first")
	}

	resetCount := 0
	for _, asin := range cleanASINs {
		if workDir != "" {
			bookWork := filepath.Join(workDir, asin)
			if subpathContained(workDir, bookWork) && filepath.Clean(bookWork) != filepath.Clean(workDir) {
				if err := os.RemoveAll(bookWork); err != nil {
					return resetCount, fmt.Errorf("clear staging for %s: %w", asin, err)
				}
			}
		}
		if err := db.ResetBook(asin); err != nil {
			return resetCount, err
		}
		s.logf("reset %s (ready to download again)", asin)
		resetCount++
	}
	return resetCount, nil
}

func normalizeStageASINs(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, a := range in {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		if _, ok := seen[a]; ok {
			continue
		}
		seen[a] = struct{}{}
		out = append(out, a)
	}
	return out
}

func needsDownloadForBook(row BookRow) bool {
	if row.Status == store.StatusConverted || row.Status == store.StatusDone {
		return false
	}
	if row.Status == store.StatusDownloaded && row.StagedSourcePath != "" {
		return false
	}
	if row.Status == store.StatusFailed && row.StagedSourcePath != "" && fileExists(row.StagedSourcePath) {
		return false
	}
	return true
}

func prefixFailure(prefix, msg string) string {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return strings.TrimSuffix(prefix, ": ")
	}
	if strings.HasPrefix(strings.ToLower(msg), strings.ToLower(prefix)) {
		return msg
	}
	return prefix + msg
}

func capitalizeLabel(s string) string {
	if s == "" {
		return "Operation"
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func formatStageFailures(stage string, failed, dlFailed, cvFailed int, firstPhase, firstTitle, firstErr string) string {
	if failed <= 0 {
		return ""
	}
	phase := firstPhase
	if phase == "" {
		phase = stage
	}
	label := firstTitle
	if label == "" {
		label = "selected book"
	}
	detail := firstErr
	if detail == "" {
		detail = "unknown error"
	}
	if failed == 1 {
		return fmt.Sprintf("%s failed for %q: %s", capitalizeLabel(phase), label, detail)
	}
	if stage == "download_convert" {
		return fmt.Sprintf("%d books failed (%d download, %d convert) — e.g. %s failed for %q: %s",
			failed, dlFailed, cvFailed, phase, label, detail)
	}
	return fmt.Sprintf("%d books failed during %s — e.g. %q: %s", failed, stage, label, detail)
}

func (s *AppService) startStage(stage string, asins []string, destDir string) error {
	asins = normalizeStageASINs(asins)
	if len(asins) == 0 {
		return fmt.Errorf("select at least one book first")
	}
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return fmt.Errorf("another %s task is already running", s.activeStage)
	}
	if s.db == nil {
		s.mu.Unlock()
		return fmt.Errorf("database not open")
	}
	anyNeedsDownload := stage == "download"
	if stage == "download_convert" {
		for _, asin := range asins {
			b, gerr := s.db.GetBook(asin)
			if gerr != nil || needsDownloadForBook(s.bookRowFromStore(b)) {
				anyNeedsDownload = true
				break
			}
		}
	}
	if (stage == "download" || (stage == "download_convert" && anyNeedsDownload)) && s.auth == nil {
		s.mu.Unlock()
		return fmt.Errorf("sign in to Audible before downloading")
	}
	var saveMovedDest bool
	if stage == "move" {
		effectiveLib := s.cfg.LibraryDir
		if destDir != "" {
			effectiveLib = destDir
		}
		if err := validateDirs(effectiveLib, s.cfg.WorkDir); err != nil {
			s.mu.Unlock()
			return err
		}
		if destDir != "" && s.cfg.LibraryDir != destDir {
			s.cfg.LibraryDir = destDir
			s.refreshNoticesLocked()
			saveMovedDest = true
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.running = true
	s.activeStage = stage
	s.lastErr = ""
	cfg := s.cfg
	db := s.db
	auth := s.auth
	s.mu.Unlock()

	if saveMovedDest {
		_ = s.saveConfig()
	}

	if destDir != "" {
		cfg.LibraryDir = destDir
	}

	emit("stage:start", map[string]any{"stage": stage, "total": len(asins)})

	go func() {
		localOnly := stage != "download" && !(stage == "download_convert" && anyNeedsDownload)
		p, err := pipeline.New(pipeline.Config{
			LibraryDir:  cfg.LibraryDir,
			WorkDir:     cfg.WorkDir,
			StatePath:   cfg.StatePath,
			Marketplace: cfg.Marketplace,
			Prefer:      cfg.Prefer,
			Naming:      cfg.Naming,
			KeepSource:  cfg.KeepSource,
			Overwrite:   stage == "move",
			LocalOnly:   localOnly,
			Store:       db,
			Auth:        auth,
		})
		if err != nil {
			s.logf("ERROR (%s): %v", stage, err)
			s.finishStage(StageSummary{Stage: stage, Error: err.Error()})
			return
		}
		p.Logf = func(format string, args ...any) { s.logf(format, args...) }

		total := len(asins)
		makeBookOpts := func(phase string, bookIdx, bookTotal int) pipeline.StageOptions {
			return pipeline.StageOptions{
				OnBookStart: func(i, n int, asin, title string) {
					cur := i
					tot := n
					if bookIdx > 0 && bookTotal > 0 {
						cur = bookIdx
						tot = bookTotal
					}
					emit("stage:progress", map[string]any{
						"stage":      phase,
						"current":    cur,
						"total":      tot,
						"asin":       asin,
						"title":      title,
						"bytesDone":  0,
						"bytesTotal": 0,
					})
				},
				OnByteProgress: func(asin, title string, written, bytesTotal int64) {
					cur := bookIdx
					tot := bookTotal
					if tot <= 0 {
						tot = total
					}
					emit("stage:progress", map[string]any{
						"stage":      phase,
						"current":    cur,
						"total":      tot,
						"asin":       asin,
						"title":      title,
						"bytesDone":  written,
						"bytesTotal": bytesTotal,
					})
				},
				OnBookDone: func(i, n int, res pipeline.BookResult) {
					if b, gerr := db.GetBook(res.ASIN); gerr == nil {
						emit("stage:book", s.bookRowFromStore(b))
					}
				},
				OnLog: func(msg string) {
					s.logf("%s", msg)
				},
			}
		}

		sum := StageSummary{Stage: stage}
		if stage == "download_convert" {
			var dlFailed, cvFailed int
			var firstPhase, firstTitle, firstErr string
			recordFailure := func(phase, asin, title, msg string) {
				if title == "" {
					title = asin
				}
				if phase == "download" {
					dlFailed++
				} else {
					cvFailed++
				}
				sum.Failed++
				if firstErr == "" {
					firstPhase = phase
					firstTitle = title
					firstErr = msg
				}
			}

			for i, asin := range asins {
				if ctx.Err() != nil {
					sum.Error = ctx.Err().Error()
					break
				}
				b, gerr := db.GetBook(asin)
				if gerr != nil {
					msg := gerr.Error()
					s.logf("ERROR (download %s): %v", asin, gerr)
					recordFailure("download", asin, asin, msg)
					continue
				}
				row := s.bookRowFromStore(b)
				title := b.Title
				if title == "" {
					title = asin
				}
				if row.Status == store.StatusConverted || row.Status == store.StatusDone {
					sum.Skipped++
					continue
				}

				if needsDownloadForBook(row) {
					dlRes, dlErr := p.Download(ctx, []string{asin}, makeBookOpts("download", i+1, total))
					if dlErr != nil {
						if ctx.Err() != nil {
							sum.Error = ctx.Err().Error()
							s.logf("ERROR (download): %v", dlErr)
							break
						}
						msg := dlErr.Error()
						_ = db.UpdateBookFailed(asin, prefixFailure("download failed: ", msg))
						if updated, uerr := db.GetBook(asin); uerr == nil {
							emit("stage:book", s.bookRowFromStore(updated))
						}
						s.logf("ERROR (download %s): %s", asin, msg)
						recordFailure("download", asin, title, msg)
						continue
					}
					if len(dlRes) == 0 || dlRes[0].Status == pipeline.StatusFailed {
						msg := "download failed"
						if len(dlRes) > 0 && dlRes[0].Error != "" {
							msg = dlRes[0].Error
						}
						_ = db.UpdateBookFailed(asin, prefixFailure("download failed: ", msg))
						if updated, uerr := db.GetBook(asin); uerr == nil {
							emit("stage:book", s.bookRowFromStore(updated))
						}
						s.logf("ERROR (download %s): %s", asin, msg)
						recordFailure("download", asin, title, msg)
						continue
					}
				}

				if ctx.Err() != nil {
					sum.Error = ctx.Err().Error()
					break
				}
				cvRes, cvErr := p.Convert(ctx, []string{asin}, makeBookOpts("convert", i+1, total))
				if cvErr != nil {
					if ctx.Err() != nil {
						sum.Error = ctx.Err().Error()
						s.logf("ERROR (convert): %v", cvErr)
						break
					}
					msg := cvErr.Error()
					_ = db.UpdateBookFailed(asin, prefixFailure("convert failed: ", msg))
					if updated, uerr := db.GetBook(asin); uerr == nil {
						emit("stage:book", s.bookRowFromStore(updated))
					}
					s.logf("ERROR (convert %s): %s", asin, msg)
					recordFailure("convert", asin, title, msg)
					continue
				}
				if len(cvRes) == 0 || cvRes[0].Status == pipeline.StatusFailed {
					msg := "convert failed"
					if len(cvRes) > 0 && cvRes[0].Error != "" {
						msg = cvRes[0].Error
					}
					_ = db.UpdateBookFailed(asin, prefixFailure("convert failed: ", msg))
					if updated, uerr := db.GetBook(asin); uerr == nil {
						emit("stage:book", s.bookRowFromStore(updated))
					}
					s.logf("ERROR (convert %s): %s", asin, msg)
					recordFailure("convert", asin, title, msg)
					continue
				}
				sum.Done++
			}
			if sum.Error == "" && sum.Failed > 0 {
				sum.Error = formatStageFailures("download_convert", sum.Failed, dlFailed, cvFailed, firstPhase, firstTitle, firstErr)
			}
			s.finishStage(sum)
			return
		}

		currentIdx := 0
		opts := pipeline.StageOptions{
			OnBookStart: func(i, n int, asin, title string) {
				currentIdx = i
				emit("stage:progress", map[string]any{
					"stage":      stage,
					"current":    i,
					"total":      n,
					"asin":       asin,
					"title":      title,
					"bytesDone":  0,
					"bytesTotal": 0,
				})
			},
			OnByteProgress: func(asin, title string, written, bytesTotal int64) {
				emit("stage:progress", map[string]any{
					"stage":      stage,
					"current":    currentIdx,
					"total":      total,
					"asin":       asin,
					"title":      title,
					"bytesDone":  written,
					"bytesTotal": bytesTotal,
				})
			},
			OnBookDone: func(i, n int, res pipeline.BookResult) {
				if b, gerr := db.GetBook(res.ASIN); gerr == nil {
					emit("stage:book", s.bookRowFromStore(b))
				}
			},
			OnLog: func(msg string) {
				s.logf("%s", msg)
			},
		}

		var results []pipeline.BookResult
		switch stage {
		case "download":
			results, err = p.Download(ctx, asins, opts)
		case "convert":
			results, err = p.Convert(ctx, asins, opts)
		case "move":
			results, err = p.Move(ctx, asins, cfg.LibraryDir, opts)
		}

		if err != nil {
			sum.Error = err.Error()
			s.logf("ERROR (%s): %v", stage, err)
		}
		var firstTitle, firstErr string
		for _, r := range results {
			switch r.Status {
			case pipeline.StatusDone:
				sum.Done++
			case pipeline.StatusSkipped:
				sum.Skipped++
			case pipeline.StatusFailed:
				sum.Failed++
				if firstErr == "" {
					firstTitle = r.Title
					if firstTitle == "" {
						firstTitle = r.ASIN
					}
					firstErr = r.Error
				}
			}
		}
		if sum.Error == "" && sum.Failed > 0 {
			sum.Error = formatStageFailures(stage, sum.Failed, 0, 0, stage, firstTitle, firstErr)
		}
		s.finishStage(sum)
	}()
	return nil
}

func (s *AppService) finishStage(sum StageSummary) {
	s.mu.Lock()
	s.running = false
	s.activeStage = ""
	s.cancel = nil
	if sum.Error != "" {
		s.lastErr = sum.Error
	}
	hook := s.onStageDone
	s.mu.Unlock()
	emit("stage:done", sum)
	if hook != nil {
		hook(sum)
	}
}

// Stop cancels the current stage run.
func (s *AppService) Stop() error {
	s.mu.Lock()
	cancel := s.cancel
	authCancel := s.authCancel
	updateCancel := s.updateCancel
	s.mu.Unlock()
	if updateCancel != nil {
		updateCancel()
	}
	if authCancel != nil {
		authCancel()
	}
	if cancel != nil {
		cancel()
	}
	return nil
}

func (s *AppService) isAllowedRevealPath(absPath string) bool {
	s.mu.Lock()
	libDir := s.cfg.LibraryDir
	workDir := s.cfg.WorkDir
	db := s.db
	s.mu.Unlock()

	if subpathContained(libDir, absPath) || subpathContained(workDir, absPath) {
		return true
	}
	if db != nil && db.HasOutputPath(absPath) {
		return true
	}
	return false
}

func isMacBundleDir(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".app", ".pkg", ".bundle", ".framework", ".workflow", ".prefpane", ".command":
		return true
	default:
		return false
	}
}

func startAndReap(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// Reveal opens the containing folder or highlights the M4B in Finder/Explorer.
func (s *AppService) Reveal(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	if strings.HasPrefix(path, "-") || strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, "//") || strings.ContainsRune(path, 0) {
		return fmt.Errorf("invalid reveal path")
	}
	abs, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return err
	}
	if !s.isAllowedRevealPath(abs) {
		return fmt.Errorf("refusing to open path outside library")
	}
	fi, err := os.Lstat(abs)
	if err != nil {
		return err
	}
	switch runtime.GOOS {
	case "darwin":
		if fi.IsDir() && !isMacBundleDir(abs) {
			return startAndReap(exec.Command("open", abs))
		}
		return startAndReap(exec.Command("open", "-R", abs))
	case "windows":
		if fi.IsDir() {
			return startAndReap(exec.Command("explorer", abs))
		}
		return startAndReap(exec.Command("explorer", "/select,"+abs))
	default:
		target := abs
		if !fi.IsDir() {
			target = filepath.Dir(abs)
		}
		return startAndReap(exec.Command("xdg-open", target))
	}
}

func emit(name string, data ...any) {
	app := application.Get()
	if app == nil {
		return
	}
	app.Event.Emit(name, data...)
}

func first(v []string) string {
	if len(v) > 0 {
		return v[0]
	}
	return ""
}
