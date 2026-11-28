package middleware

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func imageProcessDB(t *testing.T, driver, dsn string) *gorm.DB {
	t.Helper()
	var dialector gorm.Dialector
	switch driver {
	case "postgres":
		dialector = postgres.Open(dsn)
	case "mysql":
		dialector = mysql.Open(dsn)
	default:
		dialector = sqlite.Open(dsn)
	}
	db, err := gorm.Open(dialector, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(2)
	t.Cleanup(func() { conn.Close() })
	return db
}

// Run by the parent as a new OS process: no inherited Go mutexes, Gin state or DB pool.
type killAfterImagePutStore struct{ service.ObjectStore }

func (s killAfterImagePutStore) Put(ctx context.Context, key string, r io.Reader, contentType string) (service.StoredObject, error) {
	result, err := s.ObjectStore.Put(ctx, key, r, contentType)
	if err == nil {
		process, _ := os.FindProcess(os.Getpid())
		_ = process.Kill()
		select {}
	}
	return result, err
}

func TestImageSubmissionProcessWorker(t *testing.T) {
	if os.Getenv("BEEFAPI_IMAGE_TEST_WORKER") != "1" {
		t.Skip("subprocess helper")
	}
	spoolRoot := os.Getenv("BEEFAPI_IMAGE_TEST_SPOOL")
	if spoolRoot == "" {
		spoolRoot = filepath.Join(os.Getenv("BEEFAPI_IMAGE_TEST_STORE"), ".image-receipts-pending")
	}
	t.Cleanup(service.SetImageReceiptSpoolRootForTest(spoolRoot))
	model.DB = imageProcessDB(t, os.Getenv("BEEFAPI_IMAGE_TEST_DRIVER"), os.Getenv("BEEFAPI_IMAGE_TEST_DSN"))
	var store service.ObjectStore = service.NewLocalObjectStore(os.Getenv("BEEFAPI_IMAGE_TEST_STORE"))
	if os.Getenv("BEEFAPI_IMAGE_TEST_FAIL_PUT") == "1" {
		store = failingImageReceiptStore{store}
	}
	if os.Getenv("BEEFAPI_IMAGE_TEST_KILL_BEFORE_PUT") == "1" {
		store = killBeforeImagePutStore{store}
	}
	if os.Getenv("BEEFAPI_IMAGE_TEST_KILL_AFTER_PUT") == "1" {
		store = killAfterImagePutStore{store}
	}
	restore := service.SetArtifactObjectStoreForTest(store)
	defer restore()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(BodyStorageCleanup(), func(c *gin.Context) {
		c.Set("id", 100)
		c.Set("token_site_scope", model.WalletMarketDomestic)
		common.SetContextKey(c, constant.ContextKeyTokenId, 200)
		c.Set(common.RequestIdKey, "process-original")
	}, ImageSubmissionGuard())
	r.POST("/v1/images/generations", func(c *gin.Context) {
		req, err := http.NewRequestWithContext(c.Request.Context(), "POST", os.Getenv("BEEFAPI_IMAGE_TEST_UPSTREAM"), strings.NewReader("generate"))
		require.NoError(t, err)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		c.Data(resp.StatusCode, "application/json", body)
	})
	response := imageGuardCall(r, imageGuardRequest(`{"model":"test"}`, os.Getenv("BEEFAPI_IMAGE_TEST_KEY")))
	require.NoError(t, os.WriteFile(os.Getenv("BEEFAPI_IMAGE_TEST_OUTPUT"), []byte(strconv.Itoa(response.Code)+"\n"+response.Body.String()), 0600))
}

func TestImageSubmissionIndependentProcessesAndKilledOwner(t *testing.T) {
	databases := []struct{ name, driver, dsn string }{{"sqlite", "sqlite", filepath.Join(t.TempDir(), "images.db") + "?_pragma=busy_timeout(15000)&_pragma=journal_mode(WAL)"}}
	// Explicit opt-in targets only disposable loopback databases. No production DSN is accepted.
	if os.Getenv("BEEFAPI_IMAGE_TEST_EXTERNAL_DBS") == "1" {
		databases = append(databases, struct{ name, driver, dsn string }{"postgres16", "postgres", "host=127.0.0.1 port=59230 user=postgres dbname=image_retry_test sslmode=disable"}, struct{ name, driver, dsn string }{"mysql57", "mysql", "root@tcp(127.0.0.1:59233)/image_retry_test?parseTime=true"}, struct{ name, driver, dsn string }{"mysql57_found_rows", "mysql", "root@tcp(127.0.0.1:59233)/image_retry_test?parseTime=true&clientFoundRows=true"})
	}
	for _, database := range databases {
		t.Run(database.name, func(t *testing.T) {
			db := imageProcessDB(t, database.driver, database.dsn)
			require.NoError(t, db.AutoMigrate(&model.ImageSubmission{}))
			store := t.TempDir()
			key := fmt.Sprintf("process-%d", time.Now().UnixNano())
			var calls atomic.Int32
			accepted, release := make(chan struct{}), make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path == "/crash" {
					close(accepted)
					<-release
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"data":[{"b64_json":"first"},{"b64_json":"second"}],"usage":{"images":2},"unknown":"preserve"}`))
			}))
			defer upstream.Close()
			newCommand := func(requestKey, objectStore, path string) (*exec.Cmd, string) {
				output := filepath.Join(t.TempDir(), "response")
				ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
				t.Cleanup(cancel)
				cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestImageSubmissionProcessWorker$", "-test.count=1")
				cmd.Env = append(os.Environ(), "BEEFAPI_IMAGE_TEST_WORKER=1", "BEEFAPI_IMAGE_TEST_DRIVER="+database.driver, "BEEFAPI_IMAGE_TEST_DSN="+database.dsn, "BEEFAPI_IMAGE_TEST_STORE="+objectStore, "BEEFAPI_IMAGE_TEST_KEY="+requestKey, "BEEFAPI_IMAGE_TEST_UPSTREAM="+upstream.URL+path, "BEEFAPI_IMAGE_TEST_OUTPUT="+output)
				return cmd, output
			}
			run := func(requestKey, objectStore string) int {
				cmd, output := newCommand(requestKey, objectStore, "/")
				log, err := cmd.CombinedOutput()
				require.NoError(t, err, string(log))
				data, err := os.ReadFile(output)
				require.NoError(t, err)
				status, err := strconv.Atoi(strings.SplitN(string(data), "\n", 2)[0])
				require.NoError(t, err)
				return status
			}
			type outcome struct {
				status int
				err    error
				log    string
			}
			results := make(chan outcome, 8)
			for i := 0; i < 8; i++ {
				cmd, output := newCommand(key, store, "/")
				go func() {
					log, err := cmd.CombinedOutput()
					status := 0
					if err == nil {
						var data []byte
						data, err = os.ReadFile(output)
						if err == nil {
							status, err = strconv.Atoi(strings.SplitN(string(data), "\n", 2)[0])
						}
					}
					results <- outcome{status, err, string(log)}
				}()
			}
			for i := 0; i < 8; i++ {
				result := <-results
				require.NoError(t, result.err, result.log)
				require.Contains(t, []int{200, 409, 503}, result.status)
			}
			require.EqualValues(t, 1, calls.Load())
			require.Equal(t, 200, run(key, store))
			require.EqualValues(t, 1, calls.Load())
			require.Equal(t, 503, run(key, t.TempDir()))
			require.EqualValues(t, 1, calls.Load())
			// Kill the actual owner after the upstream has accepted the POST.
			cmd, _ := newCommand(key+"-crash", store, "/crash")
			require.NoError(t, cmd.Start())
			select {
			case <-accepted:
			case <-time.After(20 * time.Second):
				_ = cmd.Process.Kill()
				close(release)
				_ = cmd.Wait()
				t.Fatal("owner never reached upstream")
			}
			require.NoError(t, cmd.Process.Kill())
			_ = cmd.Wait()
			close(release)
			require.Equal(t, 409, run(key+"-crash", store))
			require.EqualValues(t, 2, calls.Load())

			// A complete object survives a crash before Put returns to the guard.
			afterPut, _ := newCommand(key+"-after-put", store, "/")
			afterPut.Env = append(afterPut.Env, "BEEFAPI_IMAGE_TEST_KILL_AFTER_PUT=1")
			log, err := afterPut.CombinedOutput()
			require.Error(t, err, string(log))
			require.EqualValues(t, 3, calls.Load())
			require.Equal(t, 200, run(key+"-after-put", store))
			require.EqualValues(t, 3, calls.Load())
			// The completed response remains recoverable after the process dies
			// before the first object PUT. A different node must not regenerate.
			beforePut, _ := newCommand(key+"-before-put", store, "/")
			beforePut.Env = append(beforePut.Env, "BEEFAPI_IMAGE_TEST_KILL_BEFORE_PUT=1")
			log, err = beforePut.CombinedOutput()
			require.Error(t, err, string(log))
			require.EqualValues(t, 4, calls.Load())
			require.Equal(t, 200, run(key+"-before-put", store))
			require.EqualValues(t, 4, calls.Load())

			// Exit after a real failed storage call. Node B shares the canonical
			// object store/DB but cannot see node A's unpublished private files.
			pendingKey := key + "-put-failed"
			nodeA, nodeB := t.TempDir()+"/pending", t.TempDir()+"/pending"
			failed, failedOutput := newCommand(pendingKey, store, "/")
			failed.Env = append(failed.Env, "BEEFAPI_IMAGE_TEST_FAIL_PUT=1", "BEEFAPI_IMAGE_TEST_SPOOL="+nodeA)
			log, err = failed.CombinedOutput()
			require.NoError(t, err, string(log))
			response, err := os.ReadFile(failedOutput)
			require.NoError(t, err)
			require.True(t, strings.HasPrefix(string(response), "409\n"))
			require.EqualValues(t, 5, calls.Load())
			nodeRequest := func(root string) (int, string) {
				cmd, out := newCommand(pendingKey, store, "/")
				cmd.Env = append(cmd.Env, "BEEFAPI_IMAGE_TEST_SPOOL="+root)
				log, err := cmd.CombinedOutput()
				require.NoError(t, err, string(log))
				data, err := os.ReadFile(out)
				require.NoError(t, err)
				parts := strings.SplitN(string(data), "\n", 2)
				status, err := strconv.Atoi(parts[0])
				require.NoError(t, err)
				return status, parts[1]
			}
			status, _ := nodeRequest(nodeB)
			require.Equal(t, 503, status)
			require.EqualValues(t, 5, calls.Load())
			status, body := nodeRequest(nodeA)
			require.Equal(t, 200, status)
			require.Equal(t, `{"data":[{"b64_json":"first"},{"b64_json":"second"}],"usage":{"images":2},"unknown":"preserve"}`, body)
			status, otherBody := nodeRequest(nodeB)
			require.Equal(t, 200, status)
			require.Equal(t, body, otherBody)
			require.EqualValues(t, 5, calls.Load())

			var rows int64
			require.NoError(t, db.Model(&model.ImageSubmission{}).Where("request_id = ?", "process-original").Count(&rows).Error)
			require.GreaterOrEqual(t, rows, int64(2))
		})
	}
}

type killBeforeImagePutStore struct{ service.ObjectStore }

func (s killBeforeImagePutStore) Put(context.Context, string, io.Reader, string) (service.StoredObject, error) {
	process, _ := os.FindProcess(os.Getpid())
	_ = process.Kill()
	select {}
}
