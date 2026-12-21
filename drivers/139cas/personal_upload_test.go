package _139cas

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/drivers/base"
	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/harmony"
	"github.com/OpenListTeam/OpenList/v4/internal/liveconfig"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	streamPkg "github.com/OpenListTeam/OpenList/v4/internal/stream"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func ensureTestClients() {
	if conf.Conf == nil {
		conf.Conf = &conf.Config{}
	}
	if base.HttpClient == nil || base.RestyClient == nil {
		base.InitClient()
	}
}

func writeTempDataFile(t *testing.T, data []byte) *os.File {
	t.Helper()
	path := filepath.Join(t.TempDir(), "payload.bin")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open temp file: %v", err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func testDeterministicBytes(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte((i*31 + 7) % 251)
	}
	return b
}

func TestCheckpointSHA256MatchesStdlibAndOpenSSLState(t *testing.T) {
	for _, size := range []int{0, 1, 63, 64, 65, 127, 128, 129, 1024, 5000} {
		data := testDeterministicBytes(size)
		want := sha256.Sum256(data)
		wantHex := hex.EncodeToString(want[:])
		for _, partSize := range []int64{64, 128, 256} {
			totalParts := int((int64(size) + partSize - 1) / partSize)
			if totalParts < 1 {
				totalParts = 1
			}
			h := newCheckpointSHA256(partSize, totalParts)
			// Feed with arbitrary chunk sizes to exercise buffering.
			for off := 0; off < len(data); {
				n := min(len(data)-off, 17+off%23)
				if _, err := h.Write(data[off : off+n]); err != nil {
					t.Fatalf("write: %v", err)
				}
				off += n
			}
			if got := h.Hex(); got != wantHex {
				t.Fatalf("size=%d partSize=%d digest=%s want %s", size, partSize, got, wantHex)
			}
			if totalParts > 1 && !h.hasAllContexts() {
				t.Fatalf("size=%d partSize=%d missing contexts", size, partSize)
			}
		}
	}

	// OpenSSL SHA256_CTX.h vector after compressing 64 'A' bytes.
	h := newCheckpointSHA256(64, 2)
	if _, err := h.Write(bytes.Repeat([]byte("A"), 128)); err != nil {
		t.Fatalf("write: %v", err)
	}
	wantState := []uint32{1823941697, 49698704, 340869601, 97698771, 2275531038, 2632819002, 1245521373, 2277435909}
	if len(h.contexts) != 2 || len(h.contexts[1]) != 8 {
		t.Fatalf("unexpected contexts shape: %+v", h.contexts)
	}
	for i, want := range wantState {
		if h.contexts[1][i] != want {
			t.Fatalf("contexts[1][%d] = %d, want %d (all=%v)", i, h.contexts[1][i], want, h.contexts[1])
		}
	}
	if h.contexts[0] != nil {
		t.Fatalf("contexts[0] = %v, want nil", h.contexts[0])
	}
}

func TestMakePersonalPartRangeIncludesHashCtx(t *testing.T) {
	size := int64(300)
	partSize := int64(64)
	totalParts := 5
	contexts := make([][]uint32, totalParts)
	for i := 1; i < totalParts; i++ {
		contexts[i] = []uint32{uint32(i), 2, 3, 4, 5, 6, 7, 8}
	}

	parts := makePersonalPartRange(size, partSize, 1, totalParts, contexts, true)
	if len(parts) != totalParts {
		t.Fatalf("parts len = %d, want %d", len(parts), totalParts)
	}
	for i, p := range parts {
		if p.PartNumber != int64(i+1) {
			t.Fatalf("part[%d].PartNumber = %d", i, p.PartNumber)
		}
		wantOffset := int64(i) * partSize
		wantSize := min(partSize, size-wantOffset)
		if p.ParallelHashCtx.PartOffset != wantOffset {
			t.Fatalf("part[%d].PartOffset = %d, want %d", i, p.ParallelHashCtx.PartOffset, wantOffset)
		}
		if p.PartSize != wantSize {
			t.Fatalf("part[%d].PartSize = %d, want %d", i, p.PartSize, wantSize)
		}
		if i == 0 {
			if len(p.ParallelHashCtx.H) != 0 {
				t.Fatalf("part[0].H = %v, want empty", p.ParallelHashCtx.H)
			}
		} else if len(p.ParallelHashCtx.H) != 8 || p.ParallelHashCtx.H[0] != uint32(i) {
			t.Fatalf("part[%d].H = %v, want prefix %d", i, p.ParallelHashCtx.H, i)
		}
	}

	noCtx := makePersonalPartRange(size, partSize, 1, totalParts, contexts, false)
	for i, p := range noCtx {
		if len(p.ParallelHashCtx.H) != 0 {
			t.Fatalf("noCtx part[%d].H = %v, want empty", i, p.ParallelHashCtx.H)
		}
	}

	page := makePersonalPartRange(101*100, 100, 1, 100, nil, false)
	if len(page) != 100 || page[99].PartNumber != 100 {
		t.Fatalf("page shape unexpected: len=%d", len(page))
	}

	empty := makePersonalPartRange(0, partSize, 1, 1, contexts, true)
	if len(empty) != 1 || empty[0].PartSize != 0 {
		t.Fatalf("zero-size parts = %+v", empty)
	}
}

func TestPersonalUploadOptionsDisguiseAndAntiHash(t *testing.T) {
	d := Yun139{Addition: Addition{
		AntiHashCode:   " AntiHash ",
		AntiHashSuffix: " .iso ",
		DisguiseUpload: true,
	}}
	opts := d.personalUploadOptions("movie.mkv")
	if opts.targetName != "movie.mkv.iso" {
		t.Fatalf("targetName = %q", opts.targetName)
	}
	if opts.uploadName != "movie.mkv.iso.jpg" {
		t.Fatalf("uploadName = %q", opts.uploadName)
	}
	if !opts.disguise || string(opts.trailer) != "AntiHash" {
		t.Fatalf("opts = %+v", opts)
	}

	// 已带后缀不重复追加
	again := d.personalUploadOptions("movie.mkv.iso")
	if again.targetName != "movie.mkv.iso" {
		t.Fatalf("targetName duplicated: %q", again.targetName)
	}

	// CAS 元数据文件不做伪装/洗码，避免破坏元数据内容
	casOpts := d.personalUploadOptions("movie.mkv.cas")
	if casOpts.disguise || len(casOpts.trailer) != 0 || casOpts.targetName != "movie.mkv.cas" || casOpts.uploadName != "movie.mkv.cas" {
		t.Fatalf("cas opts = %+v", casOpts)
	}

	d.DisguiseUpload = false
	plain := d.personalUploadOptions("movie.mkv")
	if plain.disguise || plain.uploadName != "movie.mkv.iso" {
		t.Fatalf("plain opts = %+v", plain)
	}
}

func TestPutPersonalPartRetriesAndContentTypeFallback(t *testing.T) {
	ensureTestClients()
	data := []byte("hello-world")
	f := writeTempDataFile(t, data)
	source := &personalUploadSource{file: f, origSize: int64(len(data)), size: int64(len(data))}

	t.Run("retry transient 503", func(t *testing.T) {
		var mu sync.Mutex
		attempts := 0
		var got []byte
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			attempts++
			n := attempts
			if n == 2 {
				got = body
			}
			mu.Unlock()
			if n == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte("busy"))
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		progress := newUploadProgressTracker(int64(len(data)), func(float64) {})
		var last float64
		progress.up = func(p float64) { last = p }
		err := (&Yun139{}).putPersonalPart(
			context.Background(), srv.URL, source, 0, int64(len(data)), 1, 1,
			uploadCTypeOctStream, progress, nil, nil,
		)
		if err != nil {
			t.Fatalf("putPersonalPart error = %v", err)
		}
		if attempts != 2 {
			t.Fatalf("attempts = %d, want 2", attempts)
		}
		if !bytes.Equal(got, data) {
			t.Fatalf("body = %q, want %q", got, data)
		}
		if last != 100 {
			t.Fatalf("progress = %v, want 100", last)
		}
	})

	t.Run("content-type signature fallback", func(t *testing.T) {
		var mu sync.Mutex
		attempts := 0
		var ctypes []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			mu.Lock()
			attempts++
			ctypes = append(ctypes, r.Header.Get("Content-Type"))
			mu.Unlock()
			if r.Header.Get("Content-Type") == "" {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte("invalid signature for content-type"))
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		progress := newUploadProgressTracker(int64(len(data)), func(float64) {})
		err := (&Yun139{}).putPersonalPart(
			context.Background(), srv.URL, source, 0, int64(len(data)), 1, 1,
			uploadCTypeOctStream, progress, nil, nil,
		)
		if err != nil {
			t.Fatalf("putPersonalPart error = %v", err)
		}
		if attempts != 2 {
			t.Fatalf("attempts = %d, want 2 (no retry sleep for signature fallback)", attempts)
		}
		if len(ctypes) != 2 || ctypes[0] != "" || ctypes[1] != uploadCTypeOctStream {
			t.Fatalf("ctypes = %v", ctypes)
		}
	})

	t.Run("non-retryable 400", func(t *testing.T) {
		attempts := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			attempts++
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("bad request"))
		}))
		defer srv.Close()

		progress := newUploadProgressTracker(int64(len(data)), func(float64) {})
		err := (&Yun139{}).putPersonalPart(
			context.Background(), srv.URL, source, 0, int64(len(data)), 1, 1,
			uploadCTypeOctStream, progress, nil, nil,
		)
		if err == nil {
			t.Fatal("putPersonalPart error = nil, want error")
		}
		if attempts != 1 {
			t.Fatalf("attempts = %d, want 1", attempts)
		}
		if progress.done != 0 {
			t.Fatalf("progress done = %d after failure, want rolled back to 0", progress.done)
		}
	})
}

func TestParallelPartUploaderConcurrencyGateAndBody(t *testing.T) {
	ensureTestClients()
	orig := testDeterministicBytes(1000)
	trailer := []byte("AntiHash")
	f := writeTempDataFile(t, orig)
	partSize := int64(64)
	totalSize := int64(len(orig) + len(trailer))
	totalParts := int((totalSize + partSize - 1) / partSize)
	source := &personalUploadSource{
		file:     f,
		origSize: int64(len(orig)),
		trailer:  trailer,
		size:     totalSize,
	}

	var mu sync.Mutex
	active := 0
	maxActive := 0
	gotParts := make(map[int][]byte, totalParts)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		active++
		if active > maxActive {
			maxActive = active
		}
		mu.Unlock()
		time.Sleep(30 * time.Millisecond)
		pn, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/part/"))
		mu.Lock()
		gotParts[pn] = body
		active--
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	urls := make([]string, totalParts)
	for i := range urls {
		urls[i] = srv.URL + "/part/" + strconv.Itoa(i+1)
	}
	var lastProgress float64
	var progressMu sync.Mutex
	progress := newUploadProgressTracker(totalSize, func(p float64) {
		progressMu.Lock()
		lastProgress = p
		progressMu.Unlock()
	})
	u := &personalPartUploader{
		d:          &Yun139{},
		ctx:        context.Background(),
		source:     source,
		urls:       urls,
		totalParts: totalParts,
		partSize:   partSize,
		partCType:  uploadCTypeOctetStream,
		progress:   progress,
		gate:       newUploadConnGate(2),
	}
	if err := u.run(true, 5); err != nil {
		t.Fatalf("uploader.run error = %v", err)
	}
	if maxActive > 2 {
		t.Fatalf("max active PUT = %d, want <= 2 (gate limit)", maxActive)
	}
	if maxActive < 2 {
		t.Fatalf("max active PUT = %d, want 2", maxActive)
	}
	if len(gotParts) != totalParts {
		t.Fatalf("received %d parts, want %d", len(gotParts), totalParts)
	}
	var combined bytes.Buffer
	for pn := 1; pn <= totalParts; pn++ {
		combined.Write(gotParts[pn])
	}
	want := append(append([]byte{}, orig...), trailer...)
	if !bytes.Equal(combined.Bytes(), want) {
		t.Fatalf("combined uploaded bytes mismatch: got %d want %d", combined.Len(), len(want))
	}
	progressMu.Lock()
	gotProgress := lastProgress
	progressMu.Unlock()
	if gotProgress != 100 {
		t.Fatalf("last progress = %v, want 100", gotProgress)
	}
}

func TestParallelPartUploaderPartOrderError(t *testing.T) {
	ensureTestClients()
	orig := testDeterministicBytes(128)
	f := writeTempDataFile(t, orig)
	partSize := int64(64)
	source := &personalUploadSource{file: f, origSize: int64(len(orig)), size: int64(len(orig))}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if r.URL.Path == "/part/2" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"message":"InvalidPartOrder: previousPartHashContext mismatch"}`))
			return
		}
		time.Sleep(10 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	u := &personalPartUploader{
		d:          &Yun139{},
		ctx:        context.Background(),
		source:     source,
		urls:       []string{srv.URL + "/part/1", srv.URL + "/part/2"},
		totalParts: 2,
		partSize:   partSize,
		partCType:  uploadCTypeOctetStream,
		progress:   newUploadProgressTracker(int64(len(orig)), func(float64) {}),
		gate:       newUploadConnGate(4),
	}
	err := u.run(true, 2)
	if err == nil {
		t.Fatal("uploader.run error = nil, want part order error")
	}
	var orderErr *personalPartOrderError
	if !errorsAs(err, &orderErr) {
		t.Fatalf("error type = %T (%v), want *personalPartOrderError", err, err)
	}
}

func errorsAs(err error, target **personalPartOrderError) bool {
	if err == nil {
		return false
	}
	if e, ok := err.(*personalPartOrderError); ok {
		*target = e
		return true
	}
	return isPartOrderText(err.Error())
}

type fakeUploadAPI struct {
	t *testing.T

	mu               sync.Mutex
	srv              *httptest.Server
	partSize         int64
	totalParts       int
	createBodies     []map[string]any
	createResponses  int
	getURLCalls      int
	putBodies        map[int][]byte
	putCTypes        map[int][]string
	completeBodies   []map[string]any
	updateNames      []string
	listCalls        int
	listItems        []any
	trashIDs         []string
	rejectParallel   bool
	rejectFirstCType bool
}

func newFakeUploadAPI(t *testing.T, partSize int64, totalParts int) *fakeUploadAPI {
	f := &fakeUploadAPI{
		t:          t,
		partSize:   partSize,
		totalParts: totalParts,
		putBodies:  make(map[int][]byte),
		putCTypes:  make(map[int][]string),
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeUploadAPI) handle(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/file/create" && r.Method == http.MethodPost:
		body, _ := io.ReadAll(r.Body)
		var obj map[string]any
		_ = json.Unmarshal(body, &obj)
		f.mu.Lock()
		f.createBodies = append(f.createBodies, obj)
		rejectParallel := f.rejectParallel && obj["parallelUpload"] == true
		rejectFirstCType := f.rejectFirstCType && obj["contentType"] == uploadCTypeJpeg
		f.createResponses++
		f.mu.Unlock()
		if rejectParallel {
			writeJSON(w, http.StatusOK, map[string]any{"success": false, "code": "not_support", "message": "parallelUpload not supported"})
			return
		}
		if rejectFirstCType {
			writeJSON(w, http.StatusOK, map[string]any{"success": false, "code": "bad_ct", "message": "contentType rejected"})
			return
		}
		partInfos := make([]map[string]any, 0, 100)
		for pn := 1; pn <= min(100, f.totalParts); pn++ {
			partInfos = append(partInfos, map[string]any{
				"partNumber": pn,
				"uploadUrl":  fmt.Sprintf("%s/put/%d", f.srv.URL, pn),
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"data": map[string]any{
				"fileId":    "file-id-1",
				"uploadId":  "upload-id-1",
				"partInfos": partInfos,
			},
		})
	case r.URL.Path == "/file/getUploadUrl" && r.Method == http.MethodPost:
		body, _ := io.ReadAll(r.Body)
		var req struct {
			PartInfos []struct {
				PartNumber int `json:"partNumber"`
			} `json:"partInfos"`
		}
		_ = json.Unmarshal(body, &req)
		f.mu.Lock()
		f.getURLCalls++
		f.mu.Unlock()
		partInfos := make([]map[string]any, 0, len(req.PartInfos))
		for _, p := range req.PartInfos {
			partInfos = append(partInfos, map[string]any{
				"partNumber": p.PartNumber,
				"uploadUrl":  fmt.Sprintf("%s/put/%d", f.srv.URL, p.PartNumber),
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"data":    map[string]any{"partInfos": partInfos},
		})
	case strings.HasPrefix(r.URL.Path, "/put/") && r.Method == http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		pn, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/put/"))
		f.mu.Lock()
		f.putBodies[pn] = body
		f.putCTypes[pn] = append(f.putCTypes[pn], r.Header.Get("Content-Type"))
		f.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	case r.URL.Path == "/file/complete" && r.Method == http.MethodPost:
		body, _ := io.ReadAll(r.Body)
		var obj map[string]any
		_ = json.Unmarshal(body, &obj)
		f.mu.Lock()
		f.completeBodies = append(f.completeBodies, obj)
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{}})
	case r.URL.Path == "/file/list" && r.Method == http.MethodPost:
		f.mu.Lock()
		f.listCalls++
		items := f.listItems
		f.mu.Unlock()
		if items == nil {
			items = []any{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"data": map[string]any{
				"items":          items,
				"nextPageCursor": "",
			},
		})
	case r.URL.Path == "/recyclebin/batchTrash" && r.Method == http.MethodPost:
		body, _ := io.ReadAll(r.Body)
		var req struct {
			FileIds []string `json:"fileIds"`
		}
		_ = json.Unmarshal(body, &req)
		f.mu.Lock()
		f.trashIDs = append(f.trashIDs, req.FileIds...)
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{}})
	case r.URL.Path == "/file/update" && r.Method == http.MethodPost:
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(body, &req)
		f.mu.Lock()
		f.updateNames = append(f.updateNames, req.Name)
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{}})
	default:
		f.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		writeJSON(w, http.StatusNotFound, map[string]any{"success": false, "message": "not found"})
	}
}

func (f *fakeUploadAPI) combinedPUTs(t *testing.T) []byte {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	var out bytes.Buffer
	for pn := 1; pn <= f.totalParts; pn++ {
		body, ok := f.putBodies[pn]
		if !ok {
			t.Fatalf("missing PUT body for part %d", pn)
		}
		out.Write(body)
	}
	return out.Bytes()
}

func newTestYunForAPI(srvURL string, partSize int64, workers, connLimit int) *Yun139 {
	return &Yun139{
		Addition: Addition{
			Type:                 MetaPersonalNew,
			Authorization:        "test-auth",
			CustomUploadPartSize: partSize,
			UploadPartWorkers:    workers,
			UploadConnLimit:      connLimit,
		},
		Account:           "test-account",
		PersonalCloudHost: srvURL,
	}
}

func TestPersonalPutUploadParallelPaginationAndCheckpoints(t *testing.T) {
	ensureTestClients()
	data := testDeterministicBytes(101 * 64)
	sum := sha256.Sum256(data)
	wantHash := hex.EncodeToString(sum[:])

	api := newFakeUploadAPI(t, 64, 101)
	d := newTestYunForAPI(api.srv.URL, 64, 6, 4)
	f := writeTempDataFile(t, data)
	obj := &model.Object{ID: "parent-id", Name: "parent", IsFolder: true}
	stream := &streamPkg.FileStream{
		Ctx:    context.Background(),
		Obj:    &model.Object{Name: "movie.mp4", Size: int64(len(data))},
		Reader: f,
	}
	var lastProgress float64
	var progressMu sync.Mutex
	gotObj, gotHash, err := d.personalPutUpload(context.Background(), obj, stream, func(p float64) {
		progressMu.Lock()
		lastProgress = p
		progressMu.Unlock()
	})
	if err != nil {
		t.Fatalf("personalPutUpload error = %v", err)
	}
	if gotHash != wantHash {
		t.Fatalf("hash = %s, want %s", gotHash, wantHash)
	}
	if gotObj == nil || gotObj.GetName() != "movie.mp4" || gotObj.GetSize() != int64(len(data)) || gotObj.GetID() != "file-id-1" {
		t.Fatalf("obj = %+v", gotObj)
	}
	if gotObj.GetHash().GetHash(utils.SHA256) != wantHash {
		t.Fatalf("obj SHA256 hash = %q", gotObj.GetHash().GetHash(utils.SHA256))
	}
	progressMu.Lock()
	lp := lastProgress
	progressMu.Unlock()
	if lp != 100 {
		t.Fatalf("progress = %v, want 100", lp)
	}

	api.mu.Lock()
	if len(api.createBodies) != 1 {
		t.Fatalf("create calls = %d, want 1", len(api.createBodies))
	}
	createBody := api.createBodies[0]
	if createBody["parallelUpload"] != true {
		t.Fatalf("parallelUpload = %v, want true", createBody["parallelUpload"])
	}
	if createBody["fileRenameMode"] != "force_rename" {
		t.Fatalf("fileRenameMode = %v, want force_rename", createBody["fileRenameMode"])
	}
	if createBody["contentHash"] != strings.ToUpper(wantHash) {
		t.Fatalf("create contentHash = %v, want upper hash", createBody["contentHash"])
	}
	createParts, _ := createBody["partInfos"].([]any)
	if len(createParts) != 100 {
		t.Fatalf("create partInfos len = %d, want 100", len(createParts))
	}
	p0, _ := createParts[0].(map[string]any)
	ctx0, _ := p0["parallelHashCtx"].(map[string]any)
	if _, hasH := ctx0["h"]; hasH {
		t.Fatalf("part 1 hash ctx unexpectedly has h: %v", ctx0)
	}
	p1, _ := createParts[1].(map[string]any)
	ctx1, _ := p1["parallelHashCtx"].(map[string]any)
	h1, _ := ctx1["h"].([]any)
	if len(h1) != 8 {
		t.Fatalf("part 2 hash ctx.h len = %d, want 8 (%v)", len(h1), ctx1)
	}
	if api.getURLCalls == 0 {
		t.Fatal("expected /file/getUploadUrl pagination call")
	}
	if len(api.completeBodies) != 1 {
		t.Fatalf("complete calls = %d, want 1", len(api.completeBodies))
	}
	completeBody := api.completeBodies[0]
	if completeBody["fileId"] != "file-id-1" || completeBody["uploadId"] != "upload-id-1" || completeBody["contentHash"] != wantHash {
		t.Fatalf("complete body = %v", completeBody)
	}
	api.mu.Unlock()

	if got := api.combinedPUTs(t); !bytes.Equal(got, data) {
		t.Fatalf("uploaded bytes mismatch: got %d want %d", len(got), len(data))
	}
}

func TestPersonalPutUploadAntiHashSuffixAndDisguise(t *testing.T) {
	ensureTestClients()
	data := testDeterministicBytes(100)
	code := []byte("AntiHash")
	wantContent := append(append([]byte{}, data...), code...)
	sum := sha256.Sum256(wantContent)
	wantHash := hex.EncodeToString(sum[:])
	partSize := int64(64)
	totalParts := int((int64(len(wantContent)) + partSize - 1) / partSize)

	api := newFakeUploadAPI(t, partSize, totalParts)
	api.rejectFirstCType = true
	d := newTestYunForAPI(api.srv.URL, partSize, 2, 2)
	d.AntiHashCode = "AntiHash"
	d.AntiHashSuffix = ".iso"
	d.DisguiseUpload = true
	f := writeTempDataFile(t, data)
	obj := &model.Object{ID: "parent-id", Name: "parent", IsFolder: true}
	stream := &streamPkg.FileStream{
		Ctx:    context.Background(),
		Obj:    &model.Object{Name: "video.mkv", Size: int64(len(data))},
		Reader: f,
	}
	gotObj, gotHash, err := d.personalPutUpload(context.Background(), obj, stream, func(float64) {})
	if err != nil {
		t.Fatalf("personalPutUpload error = %v", err)
	}
	if gotHash != wantHash {
		t.Fatalf("hash = %s, want %s", gotHash, wantHash)
	}
	if gotObj.GetName() != "video.mkv.iso" || gotObj.GetSize() != int64(len(wantContent)) {
		t.Fatalf("obj name=%q size=%d", gotObj.GetName(), gotObj.GetSize())
	}

	api.mu.Lock()
	if len(api.createBodies) < 2 {
		t.Fatalf("create calls = %d, want contentType fallback >=2", len(api.createBodies))
	}
	firstCreate := api.createBodies[0]
	if firstCreate["name"] != "video.mkv.iso.jpg" {
		t.Fatalf("first create name = %v", firstCreate["name"])
	}
	if firstCreate["contentType"] != uploadCTypeJpeg {
		t.Fatalf("first create contentType = %v, want image/jpeg", firstCreate["contentType"])
	}
	accepted := api.createBodies[len(api.createBodies)-1]
	if accepted["contentType"] == uploadCTypeJpeg || accepted["parallelUpload"] != true {
		t.Fatalf("accepted create = %v", accepted)
	}
	if len(api.updateNames) == 0 || api.updateNames[len(api.updateNames)-1] != "video.mkv.iso" {
		t.Fatalf("rename-back names = %v, want final video.mkv.iso", api.updateNames)
	}
	if api.listCalls == 0 {
		t.Fatal("expected /file/list call before rename-back")
	}
	api.mu.Unlock()

	if got := api.combinedPUTs(t); !bytes.Equal(got, wantContent) {
		t.Fatalf("uploaded bytes = %q, want original+AntiHash", got)
	}
}

func TestCreatePersonalUploadFallsBackToSerial(t *testing.T) {
	ensureTestClients()
	api := newFakeUploadAPI(t, 64, 2)
	api.rejectParallel = true
	d := newTestYunForAPI(api.srv.URL, 64, 4, 4)
	contexts := [][]uint32{nil, {1, 2, 3, 4, 5, 6, 7, 8}}
	res, err := d.createPersonalUploadTask(
		context.Background(), &model.Object{ID: "parent-id"},
		"movie.mp4", 128, strings.Repeat("a", 64), false, true, false,
		64, 2, contexts,
	)
	if err != nil {
		t.Fatalf("createPersonalUploadTask error = %v", err)
	}
	if res.parallel {
		t.Fatal("result.parallel = true, want serial fallback false")
	}
	if res.ctype != uploadCTypeOctStream {
		t.Fatalf("result.ctype = %q, want %q", res.ctype, uploadCTypeOctStream)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.createBodies) < 4 {
		t.Fatalf("create attempts = %d, want parallel ct fallbacks then serial", len(api.createBodies))
	}
	last := api.createBodies[len(api.createBodies)-1]
	if last["parallelUpload"] != false || last["fileRenameMode"] != "auto_rename" {
		t.Fatalf("serial create body = %v", last)
	}
	parts, _ := last["partInfos"].([]any)
	if len(parts) != 2 {
		t.Fatalf("serial partInfos len = %d, want 2", len(parts))
	}
	p1, _ := parts[1].(map[string]any)
	ctx1, _ := p1["parallelHashCtx"].(map[string]any)
	if _, hasH := ctx1["h"]; hasH {
		t.Fatalf("serial fallback partInfos should not include h: %v", ctx1)
	}
}

func TestPersonalPutUploadFallsBackToSerialOnPartOrderError(t *testing.T) {
	ensureTestClients()
	data := testDeterministicBytes(128)
	sum := sha256.Sum256(data)
	wantHash := hex.EncodeToString(sum[:])
	partSize := int64(64)
	totalParts := 2

	var mu sync.Mutex
	partOrderFailed := false
	parallelActive := false
	putCount := 0
	createBodies := make([]map[string]any, 0, 2)
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/file/create":
			body, _ := io.ReadAll(r.Body)
			var obj map[string]any
			_ = json.Unmarshal(body, &obj)
			mu.Lock()
			createBodies = append(createBodies, obj)
			parallelActive = obj["parallelUpload"] == true
			mu.Unlock()
			parts := make([]map[string]any, 0, totalParts)
			for pn := 1; pn <= totalParts; pn++ {
				parts = append(parts, map[string]any{
					"partNumber": pn,
					"uploadUrl":  fmt.Sprintf("%s/put/%d", srvURL, pn),
				})
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"success": true,
				"data": map[string]any{
					"fileId":    "file-id-1",
					"uploadId":  "upload-id-1",
					"partInfos": parts,
				},
			})
		case strings.HasPrefix(r.URL.Path, "/put/"):
			_, _ = io.Copy(io.Discard, r.Body)
			pn, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/put/"))
			mu.Lock()
			putCount++
			shouldFail := parallelActive && pn == 2 && !partOrderFailed
			if shouldFail {
				partOrderFailed = true
			}
			mu.Unlock()
			if shouldFail {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"message":"InvalidPartOrder: previousPartHashContext"}`))
				return
			}
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/file/complete":
			_, _ = io.Copy(io.Discard, r.Body)
			writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{}})
		case r.URL.Path == "/file/list":
			_, _ = io.Copy(io.Discard, r.Body)
			writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{"items": []any{}}})
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			writeJSON(w, http.StatusNotFound, map[string]any{"success": false})
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	d := newTestYunForAPI(srv.URL, partSize, 2, 2)
	f := writeTempDataFile(t, data)
	stream := &streamPkg.FileStream{
		Ctx:    context.Background(),
		Obj:    &model.Object{Name: "movie.mp4", Size: int64(len(data))},
		Reader: f,
	}
	gotObj, gotHash, err := d.personalPutUpload(context.Background(), &model.Object{ID: "parent-id"}, stream, func(float64) {})
	if err != nil {
		t.Fatalf("personalPutUpload error = %v", err)
	}
	if gotHash != wantHash || gotObj.GetName() != "movie.mp4" {
		t.Fatalf("hash=%s name=%q", gotHash, gotObj.GetName())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(createBodies) != 2 {
		t.Fatalf("create calls = %d, want 2 (parallel then serial retry)", len(createBodies))
	}
	if createBodies[0]["parallelUpload"] != true {
		t.Fatalf("first create parallelUpload = %v, want true", createBodies[0]["parallelUpload"])
	}
	if createBodies[1]["parallelUpload"] != false || createBodies[1]["fileRenameMode"] != "auto_rename" {
		t.Fatalf("second create = %v, want serial", createBodies[1])
	}
	if putCount < 4 {
		t.Fatalf("putCount = %d, want parallel attempt + serial retry", putCount)
	}
	if !partOrderFailed {
		t.Fatal("part order error was never triggered")
	}
}

func TestTailHedgeStartsBackupAndWins(t *testing.T) {
	ensureTestClients()
	oldHedge := uploadTailHedgeAfter
	uploadTailHedgeAfter = 20 * time.Millisecond
	t.Cleanup(func() { uploadTailHedgeAfter = oldHedge })

	data := testDeterministicBytes(4096)
	f := writeTempDataFile(t, data)
	source := &personalUploadSource{file: f, origSize: int64(len(data)), size: int64(len(data))}

	var mu sync.Mutex
	requests := 0
	hedgeHit := false
	hedgeBody := []byte(nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests++
		n := requests
		if n > 1 {
			hedgeHit = true
			hedgeBody = body
		}
		mu.Unlock()
		if n == 1 {
			// Primary: body fully received, but response is extremely slow.
			select {
			case <-r.Context().Done():
			case <-time.After(3 * time.Second):
			}
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	progress := newUploadProgressTracker(int64(len(data)), func(float64) {})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := (&Yun139{}).putPersonalPart(
		ctx, srv.URL, source, 0, int64(len(data)), 1, 1,
		uploadCTypeOctetStream, progress, nil, func() bool { return true },
	)
	if err != nil {
		t.Fatalf("putPersonalPart error = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !hedgeHit || requests != 2 {
		t.Fatalf("hedgeHit=%v requests=%d, want hedge request once", hedgeHit, requests)
	}
	if !bytes.Equal(hedgeBody, data) {
		t.Fatalf("hedge body mismatch: got %d bytes want %d", len(hedgeBody), len(data))
	}
	// Hedge bytes are not counted twice; primary bytes stay counted once.
	if progress.done != int64(len(data)) {
		t.Fatalf("progress.done = %d, want %d", progress.done, len(data))
	}
}

func TestTailHedgeDoesNotDeadlockOnFullGateWhenPrimaryFails(t *testing.T) {
	ensureTestClients()
	oldHedge := uploadTailHedgeAfter
	uploadTailHedgeAfter = 20 * time.Millisecond
	t.Cleanup(func() { uploadTailHedgeAfter = oldHedge })

	data := testDeterministicBytes(2048)
	f := writeTempDataFile(t, data)
	source := &personalUploadSource{file: f, origSize: int64(len(data)), size: int64(len(data))}

	var mu sync.Mutex
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		requests++
		mu.Unlock()
		time.Sleep(250 * time.Millisecond)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("bad request"))
	}))
	defer srv.Close()

	progress := newUploadProgressTracker(int64(len(data)), func(float64) {})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	err := (&Yun139{}).putPersonalPart(
		ctx, srv.URL, source, 0, int64(len(data)), 1, 1,
		uploadCTypeOctetStream, progress, newUploadConnGate(1), func() bool { return true },
	)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("putPersonalPart error = nil, want primary failure")
	}
	if ctx.Err() != nil {
		t.Fatalf("putPersonalPart blocked until context timeout (%v): %v", elapsed, err)
	}
	if elapsed > 1500*time.Millisecond {
		t.Fatalf("putPersonalPart took %v, want quick primary failure", elapsed)
	}
	if progress.done != 0 {
		t.Fatalf("progress.done = %d after failure, want rolled back to 0", progress.done)
	}
	mu.Lock()
	defer mu.Unlock()
	if requests != 1 {
		t.Fatalf("requests = %d, want 1 (hedge never obtained the only gate slot)", requests)
	}
}

func TestUploadPartReadTimeoutScalesWithPartSize(t *testing.T) {
	cases := []struct {
		length int64
		want   time.Duration
	}{
		{0, 60 * time.Second},
		{5 * utils.MB, 60 * time.Second},
		{30 * utils.MB, 120 * time.Second},
		{75 * utils.MB, 300 * time.Second},
	}
	for _, tc := range cases {
		if got := uploadPartReadTimeout(tc.length); got != tc.want {
			t.Fatalf("uploadPartReadTimeout(%d) = %v, want %v", tc.length, got, tc.want)
		}
	}
}

func TestUploadPartOrderDetection(t *testing.T) {
	for _, s := range []string{
		"InvalidPartOrder", "previous_part_hash_context", "PartHashContext mismatch",
		`{"message":"invalid part number"}`, "part-order",
	} {
		if !isPartOrderText(s) {
			t.Fatalf("isPartOrderText(%q) = false, want true", s)
		}
	}
	for _, s := range []string{"", "bad request", "timeout"} {
		if isPartOrderText(s) {
			t.Fatalf("isPartOrderText(%q) = true, want false", s)
		}
	}
	for _, st := range []int{408, 409, 425, 429, 500, 503, 599} {
		if !isRetryableUploadStatus(st) {
			t.Fatalf("isRetryableUploadStatus(%d) = false", st)
		}
	}
	for _, st := range []int{200, 400, 401, 403, 404, 600} {
		if isRetryableUploadStatus(st) {
			t.Fatalf("isRetryableUploadStatus(%d) = true", st)
		}
	}
}

var harmonyTestDBOnce sync.Once

func initHarmonyTestDB(t *testing.T) {
	t.Helper()
	harmonyTestDBOnce.Do(func() {
		if conf.Conf == nil {
			conf.Conf = &conf.Config{}
		}
		dB, err := gorm.Open(sqlite.Open("file::memory:?cache=shared"), &gorm.Config{})
		if err != nil {
			panic("failed to connect test database: " + err.Error())
		}
		db.Init(dB)
	})
}

func harmonizedListItem(id, name string) map[string]any {
	return map[string]any{
		"fileId":           id,
		"name":             name,
		"type":             "file",
		"size":             128,
		"createdAt":        "2024-01-01T00:00:00.000+08:00",
		"updatedAt":        "2024-01-01T00:00:00.000+08:00",
		"contentAuditInfo": map[string]any{"auditResult": 3},
	}
}

func TestPersonalUploadSkipsHarmonizedTarget(t *testing.T) {
	ensureTestClients()
	initHarmonyTestDB(t)
	prevSkip := liveconfig.Yun139SkipHarmony.Load()
	liveconfig.Yun139SkipHarmony.Store(true)
	t.Cleanup(func() { liveconfig.Yun139SkipHarmony.Store(prevSkip) })

	api := newFakeUploadAPI(t, 64, 2)
	api.listItems = []any{harmonizedListItem("old-harmonized-id", "movie.mp4")}
	d := newTestYunForAPI(api.srv.URL, 64, 2, 2)
	data := testDeterministicBytes(128)
	f := writeTempDataFile(t, data)
	stream := &streamPkg.FileStream{
		Ctx:    context.Background(),
		Obj:    &model.Object{Name: "movie.mp4", Size: int64(len(data))},
		Reader: f,
	}
	ctx := harmony.WithSourcePath(context.Background(), "/quark/movies/movie.mp4")
	ctx = harmony.WithTarget(ctx, "/139", "/139/movies")
	_, _, err := d.personalPutUpload(ctx, &model.Object{ID: "parent-id"}, stream, nil)
	if err == nil || !harmony.IsSkipError(err) {
		t.Fatalf("personalPutUpload error = %v, want harmony.SkipError", err)
	}
	api.mu.Lock()
	creates := len(api.createBodies)
	trash := append([]string(nil), api.trashIDs...)
	api.mu.Unlock()
	if creates != 0 {
		t.Fatalf("create calls = %d, want 0 when skipping harmonized target", creates)
	}
	if len(trash) != 0 {
		t.Fatalf("unexpected trash calls: %v", trash)
	}
	records, err := harmony.ListRecords("/139")
	if err != nil {
		t.Fatalf("ListRecords error = %v", err)
	}
	var found *model.HarmonyRecord
	for i := range records {
		if records[i].Name == "movie.mp4" && records[i].TargetDir == "/139/movies" {
			found = &records[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("skip record not saved: %+v", records)
	}
	if found.SourcePath != "/quark/movies/movie.mp4" || found.FileId != "old-harmonized-id" || !found.Harmonized {
		t.Fatalf("skip record = %+v", found)
	}
}

func TestPersonalUploadWashDeletesTargetAndReuploads(t *testing.T) {
	ensureTestClients()
	initHarmonyTestDB(t)
	prevSkip := liveconfig.Yun139SkipHarmony.Load()
	liveconfig.Yun139SkipHarmony.Store(true)
	t.Cleanup(func() { liveconfig.Yun139SkipHarmony.Store(prevSkip) })

	api := newFakeUploadAPI(t, 64, 2)
	api.listItems = []any{harmonizedListItem("old-harmonized-id", "movie.mp4")}
	d := newTestYunForAPI(api.srv.URL, 64, 1, 2)
	data := testDeterministicBytes(64)
	f := writeTempDataFile(t, data)
	stream := &streamPkg.FileStream{
		Ctx:    context.Background(),
		Obj:    &model.Object{Name: "movie.mp4", Size: int64(len(data))},
		Reader: f,
	}
	ctx := harmony.WithWash(context.Background(), "AntiHash", "")
	obj, gotHash, err := d.personalPutUpload(ctx, &model.Object{ID: "parent-id"}, stream, nil)
	if err != nil {
		t.Fatalf("personalPutUpload wash error = %v", err)
	}
	want := append(append([]byte{}, data...), []byte("AntiHash")...)
	wantSum := sha256.Sum256(want)
	wantHash := hex.EncodeToString(wantSum[:])
	if gotHash != wantHash {
		t.Fatalf("wash hash = %s, want %s", gotHash, wantHash)
	}
	if obj == nil || obj.GetName() != "movie.mp4" {
		t.Fatalf("wash obj = %+v", obj)
	}
	api.mu.Lock()
	trash := append([]string(nil), api.trashIDs...)
	creates := len(api.createBodies)
	api.mu.Unlock()
	if len(trash) == 0 || trash[0] != "old-harmonized-id" {
		t.Fatalf("trash IDs = %v, want old-harmonized-id removed before upload", trash)
	}
	if creates == 0 {
		t.Fatal("wash did not call /file/create")
	}
	if got := api.combinedPUTs(t); !bytes.Equal(got, want) {
		t.Fatalf("uploaded bytes = %q, want original+AntiHash", got)
	}
}

func TestUploadLimitsAreNotCapped(t *testing.T) {
	prevW := liveconfig.Yun139UploadPartWorkers.Load()
	prevL := liveconfig.Yun139UploadConnLimit.Load()
	t.Cleanup(func() {
		liveconfig.Yun139UploadPartWorkers.Store(prevW)
		liveconfig.Yun139UploadConnLimit.Store(prevL)
	})

	liveconfig.Yun139UploadPartWorkers.Store(200)
	liveconfig.Yun139UploadConnLimit.Store(300)
	d := &Yun139{}
	if got := d.getUploadPartWorkers(); got != 200 {
		t.Fatalf("getUploadPartWorkers() = %d, want 200 (must not cap at 64)", got)
	}
	if got := d.getUploadConnLimit(); got != 300 {
		t.Fatalf("getUploadConnLimit() = %d, want 300 (must not cap at 64)", got)
	}
	gate := newUploadConnGate(300)
	if gate.limit != 300 || cap(gate.sem) != 300 {
		t.Fatalf("newUploadConnGate(300) = limit %d cap %d, want 300/300", gate.limit, cap(gate.sem))
	}

	// 0 表示回退到存储自身设置；存储也未设置时回退默认值。
	liveconfig.Yun139UploadPartWorkers.Store(0)
	liveconfig.Yun139UploadConnLimit.Store(0)
	d2 := &Yun139{}
	d2.Addition.UploadPartWorkers = 88
	d2.Addition.UploadConnLimit = 120
	if got := d2.getUploadPartWorkers(); got != 88 {
		t.Fatalf("storage part workers = %d, want 88", got)
	}
	if got := d2.getUploadConnLimit(); got != 120 {
		t.Fatalf("storage conn limit = %d, want 120", got)
	}
	d3 := &Yun139{}
	if got := d3.getUploadPartWorkers(); got != defaultUploadPartWorkers {
		t.Fatalf("default part workers = %d, want %d", got, defaultUploadPartWorkers)
	}
	if got := d3.getUploadConnLimit(); got != defaultUploadConnLimit {
		t.Fatalf("default conn limit = %d, want %d", got, defaultUploadConnLimit)
	}
}
