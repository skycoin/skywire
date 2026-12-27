// Package clilog cmd/skywire-cli/commands/log/log.go c4-vis-cli
package clilog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/go-version"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/net/proxy"

	"github.com/skycoin/skywire/cmd/skywire-cli/cliutil"
	clirpc "github.com/skycoin/skywire/cmd/skywire-cli/commands/rpc"
	"github.com/skycoin/skywire/deployment"
	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/cmdutil"
	deprewards "github.com/skycoin/skywire/pkg/deployment/rewards"
	"github.com/skycoin/skywire/pkg/dmsg/dmsg"
	"github.com/skycoin/skywire/pkg/dmsg/dmsgboot"
	"github.com/skycoin/skywire/pkg/dmsg/dmsghttp"
	"github.com/skycoin/skywire/pkg/logging"
)

func init() {
	logCmd.Flags().SortFlags = false //nolint:errcheck
	logCmd.Flags().BoolVarP(&logOnly, "log", "l", false, "fetch only transport logs")
	logCmd.Flags().BoolVarP(&surveyOnly, "survey", "v", false, "fetch only surveys")
	logCmd.Flags().StringVarP(&fetchFile, "file", "f", "", "fetch only a specific file from all online visors")
	logCmd.Flags().StringVarP(&fetchFrom, "pks", "k", "", "fetch only from specific public keys ; semicolon separated")
	logCmd.Flags().StringVarP(&writeDir, "dir", "d", "log_collecting", "save files to specified dir")
	logCmd.Flags().BoolVarP(&deleteOnErrors, "clean", "c", false, "delete files and folders on errors")
	logCmd.Flags().StringVar(&minv, "minv", "v1.3.19", "minimum visor version to fetch from (\"auto\" = the dynamic 14-day reward-eligibility floor from GitHub releases)")
	logCmd.Flags().StringVar(&incVer, "include-versions", "", "list of version that not satisfy our minimum version condition, but we want include them")
	logCmd.Flags().IntVarP(&duration, "duration", "n", 0, "number of days before today to fetch transport logs for")
	logCmd.Flags().BoolVar(&allVisors, "all", false, "consider all visors ; no version filtering")
	logCmd.Flags().IntVar(&batchSize, "batchSize", 50, "number of visor in each batch")
	logCmd.Flags().Int64Var(&maxFileSize, "maxfilesize", 1024, "maximum file size allowed to download during collecting logs, in KB")
	logCmd.Flags().StringVarP(&dmsgDisc, "dmsg-disc", "D", dmsgDiscURL, "dmsg discovery url\n")
	logCmd.Flags().StringVarP(&utAddr, "ut", "u", utURL, "uptime tracker url (default: TPD-integrated /uptimes)\n")
	if os.Getenv("DMSGCURL_SK") != "" {
		sk.Set(os.Getenv("DMSGCURL_SK")) //nolint:errcheck,gosec
	}
	logCmd.Flags().VarP(&sk, "sk", "s", "a random key is generated if unspecified\n\r")
	logCmd.Flags().BoolVar(&runCleanup, "cleanup", true, "run cleanup after collection (remove old/invalid files)")
	logCmd.Flags().BoolVar(&noFetch, "no-fetch", false, "fetch nothing; only clean the backup dir (for surveys visors push to the reward system)")
	logCmd.Flags().StringVar(&backupDir, "backup-dir", "log_backups", "backup directory to also clean")
	logCmd.Flags().IntVar(&maxAgeDays, "max-age", 7, "maximum age in days for files before deletion")
	logCmd.Flags().StringVar(&pruneBelowVer, "prune-below-version", "", "during cleanup, also remove existing surveys whose skywire_version is below this (e.g. v1.3.43; \"auto\" = the dynamic 14-day reward floor)")
	logCmd.Flags().StringVar(&proxyAddr, "proxy", "", "fetch via a dmsgweb SOCKS5 resolving proxy (host:port, e.g. 127.0.0.1:4443)\ninstead of this command's own dmsg client — reuses the proxy's warm\ndmsg sessions (e.g. a running `skywire dmsg web`), avoiding cold first-contact timeouts")
	logCmd.Flags().StringVar(&clirpc.Addr, "rpc", clirpc.DefaultRPCAddr, "RPC server address (env: SKYWIRE_RPC)")
}

// collectFailed is the outcome of the last Run of logCmd.
var collectFailed bool

var logCmd = &cobra.Command{
	Use:   "log",
	Short: "Survey & transport-log collection",
	Long:  fmt.Sprintf("Fetch health, survey, and transport logging from visors which are online in the TPD-integrated uptime tracker\n%[1]s/uptimes?v=v3\n%[1]s/uptimes?v=v3&visors=<pk1>;<pk2>;<pk3>", deployment.Prod.TransportDiscovery),
	// The rewards cycle calls Run itself and goes on after a failed collection, so
	// only the command line, which also calls PostRun, exits 1.
	PostRun: func(*cobra.Command, []string) {
		if collectFailed {
			cmdutil.Exit(1)
		}
	},
	Run: func(cmd *cobra.Command, _ []string) {
		collectFailed = true
		log := logging.MustGetLogger("log-collecting")
		fver, err := version.NewVersion("v1.3.17")
		if err != nil {
			log.Fatal("can't parse version for filtering fetches")
		}
		if logOnly && surveyOnly {
			log.Fatal("use of mutually exclusive flags --log and --survey")
		}
		if noFetch {
			if pruneBelowVer == "auto" {
				pruneBelowVer = minVersionFloor(log)
				log.Infof("Reward min-version floor: %s (auto, 14-day)", pruneBelowVer)
			}
			cleanupDirectory(log, backupDir, maxAgeDays, pruneBelowVer)
			collectFailed = false
			return
		}

		// The reward calc does not check the version again, so this collect and prune floor is
		// the only version gate. auto means the latest release published at least 14 days ago.
		if minv == "auto" || pruneBelowVer == "auto" {
			floor := minVersionFloor(log)
			if minv == "auto" {
				minv = floor
			}
			if pruneBelowVer == "auto" {
				pruneBelowVer = floor
			}
			log.Infof("Reward min-version floor: %s (auto, 14-day)", floor)
		}
		minimumVersion, err := version.NewVersion(minv)
		if err != nil && !allVisors {
			log.WithError(err).Errorf("Invalid --minv %q", minv)
			return
		}

		ctx, cancel := cmdutil.SignalContext(context.Background(), log)
		defer cancel()
		var finished atomic.Bool
		defer finished.Store(true) // before the cancel
		go func() {
			<-ctx.Done()
			if finished.Load() {
				return
			}
			cmdutil.Exit(1)
		}()

		// Preparing directories
		if _, err := os.ReadDir(writeDir); err != nil {
			if err := os.Mkdir(writeDir, 0750); err != nil {
				log.Error("Unable to create directory " + writeDir)
				return
			}
		}

		if err := os.Chdir(writeDir); err != nil {
			log.Error("Unable to change directory to " + writeDir)
			return
		}

		// visorTransport reaches visors over our own dmsg client, or through a --proxy dmsgweb
		// SOCKS5 proxy with warm sessions. A cold first dial can exceed the per-request timeout.
		pk, err := sk.PubKey()
		if err != nil {
			pk, sk = cipher.GenerateKeyPair()
		}

		endpoint := utAddr + "/uptimes?v=v3"
		if fetchFrom != "" {
			endpoint = utAddr + "/uptimes?v=v3&visors=" + fetchFrom
		}

		// The uptime tracker and surveys go over dmsg, either through the warm --proxy resolver
		// (which needs a survey-whitelisted key) or through this command's own dmsg client.
		var visorTransport http.RoundTripper
		if proxyAddr != "" {
			tr, perr := socks5Transport(proxyAddr)
			if perr != nil {
				log.WithError(perr).Errorf("Invalid --proxy %q", proxyAddr)
				return
			}
			visorTransport = tr
			log.Infof("Collecting via dmsgweb SOCKS5 proxy %s (http://<pk>.dmsg/...)", proxyAddr)
		} else {
			// Route the bootstrap's per-PK Entry() fallback over dmsg-HTTP by default;
			// plain-HTTP discovery is only taken with a non-prod --dmsg-disc URL.
			httpURL, dmsgURL := dmsgDiscArgs(dmsgDisc)
			bootstrap, berr := dmsgboot.BootstrapDmsg(ctx, log, pk, sk, dmsg.Prod.DmsgServers, httpURL, dmsgURL, "")
			if berr != nil {
				log.WithError(berr).Error("Failed to bootstrap dmsg client.")
				return
			}
			defer bootstrap.Close()
			dmsgC := bootstrap.Client
			// Connect to any additional servers the dmsg-disc knows about beyond the
			// embedded prod set (custom/test servers not baked into the binary).
			for _, server := range getAllDMSGServers(cmd.Flags()) {
				dmsgC.EnsureAndObtainSession(ctx, server.PK) //nolint:errcheck,gosec
			}
			visorTransport = dmsghttp.MakeHTTPTransport(ctx, dmsgC)
		}

		// The UT fetch is one large payload and gets 60s. Per-visor fetches get 10s.
		utClient := &http.Client{Transport: visorTransport, Timeout: 60 * time.Second}
		visorClient := &http.Client{Transport: visorTransport, Timeout: 10 * time.Second}

		uptimes, err := getUptimes(ctx, endpoint, utClient, log)
		if err != nil {
			log.WithError(err).Error("Unable to get data from uptime tracker.")
			return
		}
		//randomize the order of the survey collection - workaround for hanging
		//nolint:gosec // non-crypto shuffle to spread collection order, not security-sensitive
		rand.Shuffle(len(uptimes), func(i, j int) {
			uptimes[i], uptimes[j] = uptimes[j], uptimes[i]
		})

		incVerList := strings.Split(incVer, ",")

		start := time.Now()
		var bulkFolders []string
		var bulkMu sync.Mutex // bulkFolders is appended from concurrent fetch goroutines

		// fetchVisorSurvey returns true if /health failed, so it can be retried. It tries every
		// visor the UT saw today, since skipping Online=false ones silently loses their rewards.
		fetchVisorSurvey := func(key string, quiet bool) bool {
			httpC := *visorClient // shared transport (own dmsg client, or the SOCKS5 proxy)

			deleteOnError := false
			if _, err := os.ReadDir(key); err != nil {
				if err := os.Mkdir(key, 0750); err != nil {
					log.Errorf("Unable to create directory for visor %s", key)
					return false
				}
				deleteOnError = true
			}
			if err := download(ctx, log, httpC, "health", "health.json", key, maxFileSize); err != nil {
				if !quiet {
					log.Debugf("visor %s unreachable (health fetch failed) — skipping", key)
				}
				if deleteOnErrors && deleteOnError {
					bulkMu.Lock()
					bulkFolders = append(bulkFolders, key)
					bulkMu.Unlock()
				}
				return true // retry candidate
			}
			// Calc does not check the version again, so a survey below the floor must not be stored.
			// The version comes from the visor's own /health.
			healthVer := parseHealthVersion(key + "/health.json")
			includeV := contains(incVerList, healthVer)
			vver, verr := version.NewVersion(healthVer)
			eligible := true
			switch {
			case healthVer == "" && !includeV:
				log.Warnf("The version for visor %s is blank in /health — skipping survey", key)
				eligible = false
			case verr != nil && !includeV:
				log.Warnf("The version %q for visor %s (from /health) is not valid — skipping survey", healthVer, key)
				eligible = false
			case verr == nil && !allVisors && vver.LessThan(minimumVersion) && !includeV:
				log.Warnf("The version %s for visor %s does not satisfy our minimum version condition — skipping survey", healthVer, key)
				eligible = false
			}
			if !logOnly && eligible {
				// vver may be nil for unparseable versions included via
				// --include-versions; then use the current node-info API.
				if vver != nil && vver.LessThan(fver) {
					download(ctx, log, httpC, "node-info.json", "node-info.json", key, maxFileSize) //nolint:errcheck,gosec
				} else if !surveyUnchanged(ctx, log, &httpC, key) {
					// checksum unchanged → skip; falls back to a full download if the
					// visor doesn't support the checksum endpoint.
					download(ctx, log, httpC, "node-info", "node-info.json", key, maxFileSize) //nolint:errcheck,gosec
				}
			}
			if !surveyOnly {
				for i := 0; i <= duration; i++ {
					date := time.Now().AddDate(0, 0, -i).UTC().Format("2006-01-02")
					download(ctx, log, httpC, date+".csv", date+".csv", key, maxFileSize) //nolint:errcheck,gosec
				}
			}
			return false
		}

		// runPass fetches every pk concurrently in throttled batches (--batchSize per
		// batch, 15s between batches) and returns the pks that were unreachable.
		runPass := func(pks []string, quiet bool) []string {
			var passWG sync.WaitGroup
			var failedMu sync.Mutex
			var failed []string
			batch := batchSize
			for _, pk := range pks {
				passWG.Add(1)
				go func(key string) {
					defer passWG.Done()
					if fetchVisorSurvey(key, quiet) {
						failedMu.Lock()
						failed = append(failed, key)
						failedMu.Unlock()
					}
				}(pk)
				if batch > 0 {
					batch--
					if batch == 0 {
						time.Sleep(15 * time.Second)
						batch = batchSize
					}
				}
			}
			passWG.Wait()
			return failed
		}

		if fetchFile != "" {
			// A specific file was requested: fetch it from every seen-today visor, no
			// version gate and no retry pass (single explicit artifact).
			var fileWG sync.WaitGroup
			batch := batchSize
			for _, v := range uptimes {
				fileWG.Add(1)
				go func(key string) {
					defer fileWG.Done()
					httpC := *visorClient
					if _, err := os.ReadDir(key); err != nil {
						if err := os.Mkdir(key, 0750); err != nil {
							log.Errorf("Unable to create directory for visor %s", key)
							return
						}
					}
					_ = download(ctx, log, httpC, fetchFile, fetchFile, key, maxFileSize) //nolint:errcheck
				}(v.PubKey)
				if batch > 0 {
					batch--
					if batch == 0 {
						time.Sleep(15 * time.Second)
						batch = batchSize
					}
				}
			}
			fileWG.Wait()
		} else {
			pks := make([]string, 0, len(uptimes))
			for _, v := range uptimes {
				pks = append(pks, v.PubKey)
			}
			// Pass 1 silently warms the dmsg sessions and pass 2 retries the misses, so a cold
			// first dial does not look like an offline visor.
			failed := runPass(pks, true)
			if len(failed) > 0 {
				log.Infof("Retrying %d visor(s) that failed the first pass (dmsg sessions now warm)", len(failed))
				runPass(failed, false)
			}
		}

		for _, key := range bulkFolders {
			if err := os.RemoveAll(key); err != nil {
				log.Warnf("Unable to remove directory %s", key)
			}
		}
		log.Infof("Collection Duration: %s", time.Since(start))

		// Run cleanup if enabled
		if runCleanup {
			cleanupStart := time.Now()
			log.Info("Running cleanup...")

			// cwd is the collection dir here (Chdir(writeDir) above). Capture it before
			// stepping back out, so we can stage its contents into the backup dir.
			collectingDir, _ := os.Getwd() //nolint:errcheck

			// Clean the collection directory (current working directory)
			cleanupDirectory(log, ".", maxAgeDays, pruneBelowVer)

			// Also clean the backup directory if it exists
			// Need to go back to original directory first
			if err := os.Chdir(".."); err == nil {
				if _, err := os.Stat(backupDir); err == nil {
					cleanupDirectory(log, backupDir, maxAgeDays, pruneBelowVer)
				}
				// Stage the pruned surveys into the backup dir the reward calc reads.
				// The merge is additive and keeps files that are only in the destination.
				backupAbs := backupDir
				if !filepath.IsAbs(backupDir) {
					if wd, e := os.Getwd(); e == nil {
						backupAbs = filepath.Join(wd, backupDir)
					}
				}
				if collectingDir != "" {
					syncToBackup(log, collectingDir, backupAbs)
				}
			}

			log.Infof("Cleanup Duration: %s", time.Since(cleanupStart))
		}

		log.Infof("Total Process Duration: %s", time.Since(start))
		collectFailed = false
	},
}

// parseHealthVersion returns build_info.version from health.json, or "" on failure.
// It decides eligibility, since the uptime tracker's version can be stale.
func parseHealthVersion(path string) string {
	data, err := os.ReadFile(path) //nolint:gosec
	if err != nil {
		return ""
	}
	var doc struct {
		BuildInfo struct {
			Version string `json:"version"`
		} `json:"build_info"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return ""
	}
	return doc.BuildInfo.Version
}

// surveyUnchanged reports whether the remote survey checksum matches the local file.
// It returns false on any error, including 404, so the survey is downloaded again.
func surveyUnchanged(ctx context.Context, log *logging.Logger, httpC *http.Client, pubkey string) bool {
	// Check if local file exists
	localPath := pubkey + "/node-info.json"
	localData, err := os.ReadFile(localPath) //nolint:gosec
	if err != nil || len(localData) == 0 {
		return false
	}

	// Compute local checksum
	localSum := sha256.Sum256(localData)
	localHex := hex.EncodeToString(localSum[:])

	// Fetch remote checksum
	target := visorURL(pubkey, "node-info/checksum")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return false
	}
	resp, err := httpC.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		// 404 or any other error — visor doesn't support checksum endpoint, re-download
		return false
	}

	var result struct {
		SHA256 string `json:"sha256"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return false
	}

	if result.SHA256 == localHex {
		log.Debugf("Survey unchanged for visor %s (checksum match)", pubkey)
		return true
	}
	return false
}

// minVersionFallback is the floor used when the GitHub releases API cannot be reached.
// Keep it bumped to a recent known-good version.
const minVersionFallback = "v1.3.53"

// minVersionFloor returns the newest release at least 14 days old (mainnet_rules.md).
// It is cached 1h for GitHub's 60/hr limit, always uses clearnet, and has a fallback.
func minVersionFloor(log *logging.Logger) string {
	cache := filepath.Join(os.TempDir(), "skywire_minversion.cache")
	if fi, err := os.Stat(cache); err == nil && time.Since(fi.ModTime()) < time.Hour {
		if b, err := os.ReadFile(cache); err == nil { //nolint:gosec
			if v := strings.TrimSpace(string(b)); v != "" {
				return v
			}
		}
	}
	v := fetchMinVersionFromGitHub()
	if v == "" {
		log.Warnf("Could not compute reward min-version from GitHub releases; using fallback %s", minVersionFallback)
		return minVersionFallback
	}
	_ = os.WriteFile(cache, []byte(v+"\n"), 0644) //nolint:errcheck,gosec
	return v
}

func fetchMinVersionFromGitHub() string {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	releases, err := deprewards.ReleasesFetch(ctx)
	if err != nil {
		return ""
	}
	return deprewards.MinVersion(releases, time.Now())
}

// visorURL builds the URL for path on a visor, as http://<pk>.dmsg/ through --proxy
// or else dmsg://<pk>:80/.
func visorURL(pubkey, path string) string {
	if proxyAddr != "" {
		return "http://" + pubkey + ".dmsg/" + path
	}
	return fmt.Sprintf("dmsg://%s:80/%s", pubkey, path)
}

// socks5Transport dials through the SOCKS5 proxy at addr and resolves names remotely
// (socks5h), so the proxy resolves <pk>.dmsg.
func socks5Transport(addr string) (*http.Transport, error) {
	d, err := proxy.SOCKS5("tcp", addr, nil, cliutil.LoopbackDialer)
	if err != nil {
		return nil, err
	}
	cd, ok := d.(proxy.ContextDialer)
	if !ok {
		return nil, fmt.Errorf("socks5 dialer for %s does not support contexts", addr)
	}
	return &http.Transport{DialContext: cd.DialContext}, nil
}

// dmsgToProxyURL rewrites dmsg://<pk>:<port>/<path> to the http://<pk>.dmsg/<path>
// form the SOCKS5 resolving proxy understands (it maps <pk>.dmsg to dmsg port 80).
func dmsgToProxyURL(dmsgURL string) string {
	s := strings.TrimPrefix(dmsgURL, "dmsg://")
	host, rest := s, ""
	if i := strings.IndexByte(s, '/'); i >= 0 {
		host, rest = s[:i], s[i:]
	}
	if i := strings.IndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	return "http://" + host + ".dmsg" + rest
}

func download(ctx context.Context, log *logging.Logger, httpC http.Client, targetPath, fileName, pubkey string, maxSize int64) error {
	target := visorURL(pubkey, targetPath)
	err := fileStagedWrite(filepath.Join(pubkey, fileName), func(w io.Writer) error {
		return downloadDmsg(ctx, log, &httpC, w, target, maxSize)
	})
	if err != nil {
		log.WithError(err).Errorf("The %s for visor %s not available", fileName, pubkey)
	}
	return err
}

// fileStagedWrite fills path through a file beside it, so a failed write leaves
// the old one as it was.
func fileStagedWrite(path string, write func(io.Writer) error) error {
	staged := path + ".part"
	f, err := os.Create(staged) //nolint:gosec
	if err != nil {
		return err
	}
	if err = errors.Join(write(f), f.Close()); err == nil {
		err = os.Rename(staged, path)
	}
	if err != nil {
		_ = os.Remove(staged) //nolint:errcheck
	}
	return err
}

// downloadDmsg downloads a file from the given URL into 'w'.
func downloadDmsg(ctx context.Context, log logging.FieldLogger, httpC *http.Client, w io.Writer, urlStr string, maxSize int64) error {
	req, err := http.NewRequest(http.MethodGet, urlStr, nil)
	if err != nil {
		log.WithError(err).Fatal("Failed to formulate HTTP request.")
	}
	resp, err := httpC.Do(req) //nolint:gosec
	if err != nil {
		return fmt.Errorf("failed to connect to HTTP server: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		return &httpError{Status: resp.StatusCode}
	}
	if maxSize > 0 && resp.ContentLength > maxSize*1024 {
		return fmt.Errorf("requested file size is more than allowed size: %d KB > %d KB", (resp.ContentLength / 1024), maxSize)
	}
	body := io.Reader(resp.Body)
	if maxSize > 0 {
		// A chunked answer declares no length. One byte over the limit shows it.
		body = io.LimitReader(resp.Body, maxSize*1024+1)
	}
	n, err := CancellableCopy(ctx, w, io.NopCloser(body), resp.ContentLength)
	if err != nil {
		return fmt.Errorf("download failed at %d/%dB: %w", n, resp.ContentLength, err)
	}
	if maxSize > 0 && n > maxSize*1024 {
		return fmt.Errorf("file is larger than the allowed %d KB", maxSize)
	}
	return nil
}

type readerFunc func(p []byte) (n int, err error)

func (rf readerFunc) Read(p []byte) (n int, err error) { return rf(p) }

// CancellableCopy will call the Reader and Writer interface multiple time, in order
// to copy by chunk (avoiding loading the whole file in memory).
func CancellableCopy(ctx context.Context, w io.Writer, body io.ReadCloser, length int64) (int64, error) {

	n, err := io.Copy(io.MultiWriter(w, &ProgressWriter{Total: length}), readerFunc(func(p []byte) (int, error) {

		// golang non-blocking channel: https://gobyexample.com/non-blocking-channel-operations
		select {

		// if context has been canceled
		case <-ctx.Done():
			// stop process and propagate "Download Canceled" error
			return 0, errors.New("Download Canceled")
		default:
			// otherwise just run default io.Reader implementation
			return body.Read(p)
		}
	}))
	return n, err
}

// ProgressWriter prints the progress of a download to stdout.
type ProgressWriter struct {
	Current atomic.Int64
	Total   int64
}

// Write implements io.Writer
func (pw *ProgressWriter) Write(p []byte) (int, error) {
	n := len(p)

	current := pw.Current.Add(int64(n))
	total := pw.Total
	if total <= 0 {
		cmdutil.Printf("Downloading: %dB\r", current)
		return n, nil
	}
	pc := fmt.Sprintf("%d%%", current*100/total)
	cmdutil.Printf("Downloading: %d/%dB (%s)", current, total, pc)
	if current != total {
		cmdutil.Print("\r")
	} else {
		cmdutil.Print("\n")
	}
	return n, nil
}

// getUptimes fetches the visor list over dmsg with the shared dmsgHTTPC sessions.
// It falls back to plain HTTP only if the UT URL has no known dmsg twin.
func getUptimes(ctx context.Context, endpoint string, dmsgHTTPC *http.Client, log *logging.Logger) ([]VisorUptimeResponse, error) {
	var results []VisorUptimeResponse
	fetchURL := endpoint
	client := dmsgHTTPC
	switch {
	case strings.HasPrefix(endpoint, "dmsg://"):
		// utAddr is already a dmsg URL. --proxy reaches it as http://<pk>.dmsg/.
		if proxyAddr != "" {
			fetchURL = dmsgToProxyURL(endpoint)
		}
	case clirpc.DmsgURLForHTTP(endpoint) != "":
		dmsgEquiv := clirpc.DmsgURLForHTTP(endpoint)
		if proxyAddr != "" {
			// Reach the UT through the SOCKS5 resolving proxy as http://<pk>.dmsg/...
			fetchURL = dmsgToProxyURL(dmsgEquiv)
		} else {
			fetchURL = dmsgEquiv
		}
	case proxyAddr == "":
		log.Debugf("No dmsg twin for %s; falling back to plain HTTP for UT fetch", endpoint)
		client = &http.Client{Timeout: 60 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fetchURL, nil)
	if err != nil {
		log.Error("Error while building UT request. Error: ", err)
		return results, errors.New("Cannot get Uptime data")
	}
	response, err := client.Do(req)
	if err != nil {
		log.Error("Error while fetching data from uptime service. Error: ", err)
		return results, errors.New("Cannot get Uptime data")
	}
	defer response.Body.Close() //nolint:errcheck
	body, err := io.ReadAll(response.Body)
	if err != nil {
		log.Error("Error while reading data from uptime service. Error: ", err)
		return results, errors.New("Cannot get Uptime data")
	}
	err = json.Unmarshal(body, &results)
	if err != nil {
		log.Errorf("Error while unmarshalling data from uptime service.\nBody:\n%v\nError:\n%v ", string(body), err)
		return results, errors.New("Cannot get Uptime data")
	}
	log.Debugf("Successfully called uptime service via %s and received %d entries", fetchURL, len(results))
	return results, nil
}

func getAllDMSGServers(cmdFlags *pflag.FlagSet) []dmsgServer {
	var results []dmsgServer

	body, err := clirpc.FetchServiceURL(cmdFlags, dmsgDisc+"/dmsg-discovery/all_servers")
	if err != nil {
		return results
	}
	err = json.Unmarshal(body, &results)
	if err != nil {
		return results
	}
	return results
}

type dmsgServer struct {
	PK cipher.PubKey `json:"static"`
}

func contains(s []string, str string) bool {
	return slices.Contains(s, str)
}

type httpError struct {
	Status int
}

func (e *httpError) Error() string {
	return fmt.Sprintf("http error: %d", e.Status)
}

// syncToBackup copies src into dst like `rsync -r src/ dst`, keeping dst-only files.
// It puts fresh surveys where the reward calc reads them.
func syncToBackup(log *logging.Logger, src, dst string) {
	entries, err := os.ReadDir(src)
	if err != nil {
		log.WithError(err).Warnf("sync-to-backup: cannot read %s", src)
		return
	}
	if err := os.MkdirAll(dst, 0750); err != nil {
		log.WithError(err).Warnf("sync-to-backup: cannot create %s", dst)
		return
	}
	for _, e := range entries {
		s := filepath.Join(src, e.Name())
		d := filepath.Join(dst, e.Name())
		if e.IsDir() {
			syncToBackup(log, s, d)
			continue
		}
		if err := copyFile(s, d); err != nil {
			log.WithError(err).Warnf("sync-to-backup: copy %s -> %s", s, d)
			continue
		}
		if e.Name() == "health.json" {
			// The reward site shows this time as the last answer of the visor.
			if fi, err := e.Info(); err == nil {
				_ = os.Chtimes(d, fi.ModTime(), fi.ModTime()) //nolint:errcheck
			}
		}
	}
}

// copyFile copies src to dst, overwriting dst if it exists.
func copyFile(src, dst string) error {
	in, err := os.Open(src) //nolint:gosec
	if err != nil {
		return err
	}
	defer in.Close() //nolint:errcheck
	return fileStagedWrite(dst, func(w io.Writer) error {
		_, err := io.Copy(w, in)
		return err
	})
}

// cleanupDirectory cleans up dir. With minVersion set it also removes surveys below that
// version, regardless of age.
func cleanupDirectory(log *logging.Logger, dir string, maxAgeDays int, minVersion string) {
	log.Infof("Cleaning directory: %s", dir)

	// Get list of subdirectories (each is a visor public key)
	entries, err := os.ReadDir(dir)
	if err != nil {
		log.WithError(err).Warnf("Failed to read directory %s", dir)
		return
	}

	var minVer *version.Version
	if minVersion != "" {
		mv, err := version.NewVersion(minVersion)
		if err != nil {
			log.WithError(err).Warnf("Invalid --prune-below-version %q; skipping version prune", minVersion)
		} else {
			minVer = mv
		}
	}

	var removedFiles, removedDirs int
	maxAge := time.Duration(maxAgeDays) * 24 * time.Hour

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		visorDir := dir + "/" + entry.Name()

		// Process files in this visor directory
		files, err := os.ReadDir(visorDir)
		if err != nil {
			continue
		}

		for _, file := range files {
			if file.IsDir() {
				continue
			}

			filePath := visorDir + "/" + file.Name()
			info, err := file.Info()
			if err != nil {
				continue
			}

			shouldRemove := false
			reason := ""

			// Check file age for JSON files
			if strings.HasSuffix(file.Name(), ".json") {
				if time.Since(info.ModTime()) > maxAge {
					shouldRemove = true
					reason = "old file"
				} else if info.Size() == 0 {
					shouldRemove = true
					reason = "empty file"
				} else if !isValidJSON(filePath) {
					shouldRemove = true
					reason = "invalid JSON"
				}
			}

			// Surveys below the min version earn no rewards and confuse later calculations.
			if !shouldRemove && minVer != nil && file.Name() == "node-info.json" {
				if surveyBelowVersion(filePath, minVer) {
					shouldRemove = true
					reason = "skywire_version below " + minVersion
				}
			}

			// A download that was cut off
			if strings.HasSuffix(file.Name(), ".part") {
				shouldRemove = true
				reason = "unfinished download"
			}

			// Check for HTTP 404 error files (typically 18-19 bytes)
			if info.Size() == 18 || info.Size() == 19 {
				shouldRemove = true
				reason = "HTTP 404 error response"
			}

			// Check for empty files
			if info.Size() == 0 {
				shouldRemove = true
				reason = "empty file"
			}

			// Check CSV files for error content
			if strings.HasSuffix(file.Name(), ".csv") {
				if containsErrorContent(filePath) {
					shouldRemove = true
					reason = "contains error content"
				} else {
					// Strip CSV header if present
					stripCSVHeader(filePath, log)
				}
			}

			if shouldRemove {
				if err := os.Remove(filePath); err == nil {
					log.Debugf("Removed %s (%s)", filePath, reason)
					removedFiles++
				}
			}
		}

		// Remove empty directories
		remaining, _ := os.ReadDir(visorDir) //nolint:errcheck
		if len(remaining) == 0 {
			if err := os.Remove(visorDir); err == nil {
				log.Debugf("Removed empty directory: %s", visorDir)
				removedDirs++
			}
		}
	}

	log.Infof("Cleanup complete for %s: removed %d files and %d empty directories", dir, removedFiles, removedDirs)
}

// isValidJSON checks if a file contains valid JSON
func isValidJSON(filePath string) bool {
	data, err := os.ReadFile(filePath) //nolint:gosec
	if err != nil {
		return false
	}
	var js json.RawMessage
	return json.Unmarshal(data, &js) == nil
}

// surveyBelowVersion reports whether the survey's skywire_version is below minVer.
// Parse failures return false so bad data is not deleted.
func surveyBelowVersion(filePath string, minVer *version.Version) bool {
	data, err := os.ReadFile(filePath) //nolint:gosec
	if err != nil {
		return false
	}
	var s struct {
		SkywireVersion string `json:"skywire_version"`
	}
	if err := json.Unmarshal(data, &s); err != nil || s.SkywireVersion == "" {
		return false
	}
	// Strip any "-something" or "+something" build suffix
	v := s.SkywireVersion
	if idx := strings.IndexAny(v, "-+ "); idx > 0 {
		v = v[:idx]
	}
	parsed, err := version.NewVersion(v)
	if err != nil {
		return false
	}
	return parsed.LessThan(minVer)
}

// containsErrorContent checks if a file contains HTTP error messages
func containsErrorContent(filePath string) bool {
	data, err := os.ReadFile(filePath) //nolint:gosec
	if err != nil {
		return false
	}
	content := string(data)
	return strings.Contains(content, "404 page not found") ||
		strings.Contains(content, "Not Found")
}

// stripCSVHeader removes the header line if it matches the old transport log format
func stripCSVHeader(filePath string, log *logging.Logger) {
	data, err := os.ReadFile(filePath) //nolint:gosec
	if err != nil {
		return
	}

	content := string(data)
	if strings.HasPrefix(content, "tp_id,recv,sent,time_stamp") {
		// Find the first newline and remove everything before it
		_, after, ok := strings.Cut(content, "\n")
		if ok {
			newContent := after
			if err := os.WriteFile(filePath, []byte(newContent), 0600); err == nil { //nolint:gosec
				log.Debugf("Stripped CSV header from %s", filePath)
			}
		}
	}
}
