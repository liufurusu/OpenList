package _139cas

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/OpenListTeam/OpenList/v4/drivers/base"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
)

const casTestHash = "df5e2a9e39493efcc9ab18f571d8a80516652b5295fc5a14c6fe5aba429365cc"

func newUploadResp(exist, rapid bool) *PersonalUploadResp {
	var r PersonalUploadResp
	_ = json.Unmarshal([]byte(fmt.Sprintf(`{"data":{"exist":%v,"rapidUpload":%v}}`, exist, rapid)), &r)
	return &r
}

func TestPersonalFileItemHashInfoUsesSHA256ContentHash(t *testing.T) {
	item := PersonalFileItem{
		ContentHash:          "df5e2a9e39493efcc9ab18f571d8a80516652b5295fc5a14c6fe5aba429365cc",
		ContentHashAlgorithm: "sha256",
	}

	got := item.HashInfo().GetHash(utils.SHA256)
	if got != item.ContentHash {
		t.Fatalf("SHA256 hash = %q, want %q", got, item.ContentHash)
	}
}

func TestPersonalFileItemHashInfoIgnoresNonSHA256(t *testing.T) {
	item := PersonalFileItem{
		ContentHash:          "0123456789abcdef0123456789abcdef",
		ContentHashAlgorithm: "md5",
	}

	if got := item.HashInfo().GetHash(utils.SHA256); got != "" {
		t.Fatalf("SHA256 hash = %q, want empty", got)
	}
}

func TestShouldRestoreCASWithPCHeadersDefaultsToTrueForExistingStorage(t *testing.T) {
	cases := []Yun139{
		{},
		{Storage: model.Storage{Addition: `{}`}},
		{Storage: model.Storage{Addition: `{"restore_source_from_cas":true}`}},
		{Storage: model.Storage{Addition: `{invalid-json`}},
	}

	for _, d := range cases {
		if !d.shouldRestoreCASWithPCHeaders() {
			t.Fatalf("shouldRestoreCASWithPCHeaders() = false, want true for addition %q", d.Storage.Addition)
		}
	}
}

func TestShouldRestoreCASWithPCHeadersHonorsExplicitFalse(t *testing.T) {
	d := Yun139{Storage: model.Storage{Addition: `{"cas_restore_use_pc_headers":false}`}}

	if d.shouldRestoreCASWithPCHeaders() {
		t.Fatal("shouldRestoreCASWithPCHeaders() = true, want false")
	}
}

func TestApplyCASRestorePCHeadersDefaultPreservesExplicitFalse(t *testing.T) {
	d := Yun139{Storage: model.Storage{Addition: `{"cas_restore_use_pc_headers":false}`}}

	d.applyCASRestorePCHeadersDefault()

	if d.CASRestoreUsePCHeaders {
		t.Fatal("CASRestoreUsePCHeaders = true, want false")
	}
}

func TestApplyCASRestorePCHeadersDefaultEnablesOldStorage(t *testing.T) {
	d := Yun139{Storage: model.Storage{Addition: `{"restore_source_from_cas":true}`}}

	d.applyCASRestorePCHeadersDefault()

	if !d.CASRestoreUsePCHeaders {
		t.Fatal("CASRestoreUsePCHeaders = false, want true")
	}
}

func TestPCPersonalHeadersUsePCMarkers(t *testing.T) {
	d := Yun139{
		Account: "13800138000",
		Addition: Addition{
			UserDomainID: "fake-domain-id",
		},
	}

	headers := d.pcPersonalHeaders("{}", "2026-05-27 00:00:00", "abcdefghijklmnop", "SIGN", "1")

	if headers["x-yun-app-channel"] != pcAppChannel {
		t.Fatalf("x-yun-app-channel = %q, want %q", headers["x-yun-app-channel"], pcAppChannel)
	}
	if headers["x-huawei-channelSrc"] != pcAppChannel {
		t.Fatalf("x-huawei-channelSrc = %q, want %q", headers["x-huawei-channelSrc"], pcAppChannel)
	}
	if headers["x-yun-device-id"] == "" {
		t.Fatal("x-yun-device-id is empty")
	}
	if headers["x-yun-device-info"] != d.pcDeviceInfo() {
		t.Fatalf("x-yun-device-info = %q, want pcDeviceInfo()", headers["x-yun-device-info"])
	}
	if headers["x-yun-uni"] != "fake-domain-id" {
		t.Fatalf("x-yun-uni = %q, want fake-domain-id", headers["x-yun-uni"])
	}
	if headers["x-ExpRoute-Code"] != "routeCode=13800138000,type=2" {
		t.Fatalf("x-ExpRoute-Code = %q", headers["x-ExpRoute-Code"])
	}
}

func TestCreateBySHA256WithPostUsesRapidShapeAndCapsPartInfos(t *testing.T) {
	const fullHash = "df5e2a9e39493efcc9ab18f571d8a80516652b5295fc5a14c6fe5aba429365cc"
	d := Yun139{}
	dstDir := &model.Object{ID: "parent-id"}
	var gotPath string
	var gotBody map[string]interface{}

	resp, partInfos, err := d.createBySHA256WithPost(
		context.Background(),
		dstDir,
		"movie.mkv",
		101*5*utils.MB,
		fullHash,
		"auto_rename",
		func(path string, data interface{}, resp interface{}) ([]byte, error) {
			gotPath = path
			body, ok := data.(base.Json)
			if !ok {
				t.Fatalf("data type = %T, want base.Json", data)
			}
			gotBody = body
			return nil, nil
		},
	)
	if err != nil {
		t.Fatalf("createBySHA256WithPost() error = %v", err)
	}
	if resp == nil {
		t.Fatal("response is nil")
	}
	if gotPath != "/file/create" {
		t.Fatalf("path = %q, want /file/create", gotPath)
	}
	if len(partInfos) != 101 {
		t.Fatalf("partInfos len = %d, want 101", len(partInfos))
	}
	firstPartInfos, ok := gotBody["partInfos"].([]PartInfo)
	if !ok {
		t.Fatalf("body partInfos type = %T, want []PartInfo", gotBody["partInfos"])
	}
	if len(firstPartInfos) != 100 {
		t.Fatalf("body partInfos len = %d, want 100", len(firstPartInfos))
	}
	if gotBody["contentHash"] != fullHash {
		t.Fatalf("contentHash = %q, want full hash", gotBody["contentHash"])
	}
	if gotBody["contentHashAlgorithm"] != "SHA256" {
		t.Fatalf("contentHashAlgorithm = %q, want SHA256", gotBody["contentHashAlgorithm"])
	}
	if gotBody["parallelUpload"] != false {
		t.Fatalf("parallelUpload = %v, want false", gotBody["parallelUpload"])
	}
	if gotBody["parentFileId"] != "parent-id" {
		t.Fatalf("parentFileId = %q, want parent-id", gotBody["parentFileId"])
	}
}

func TestCreateCASRestoreBySHA256LargeFileUsesOnlyPC(t *testing.T) {
	d := Yun139{Addition: Addition{CASRestoreUsePCHeaders: true}}
	dstDir := &model.Object{ID: "parent-id"}

	pcCalls := 0
	webCalls := 0
	pcCreate := func(ctx context.Context, dstDir model.Obj, name string, size int64, fullHash string, fileRenameMode string) (*PersonalUploadResp, []PartInfo, error) {
		pcCalls++
		if pcCalls < 2 {
			return nil, nil, fmt.Errorf("transient pc failure")
		}
		return newUploadResp(true, true), nil, nil
	}
	webCreate := func(ctx context.Context, dstDir model.Obj, name string, size int64, fullHash string, fileRenameMode string) (*PersonalUploadResp, []PartInfo, error) {
		webCalls++
		return nil, nil, fmt.Errorf("web should not be used for large files")
	}

	resp, err := d.createCASRestoreBySHA256WithPosts(context.Background(), dstDir, "big.mkv", 60*utils.GB, casTestHash, pcCreate, webCreate)
	if err != nil {
		t.Fatalf("createCASRestoreBySHA256WithPosts() error = %v", err)
	}
	if pcCalls != 2 {
		t.Fatalf("pc create calls = %d, want 2 (one retry)", pcCalls)
	}
	if webCalls != 0 {
		t.Fatalf("web create calls = %d, want 0 for files > 50GiB", webCalls)
	}
	if resp == nil {
		t.Fatal("response is nil")
	}
}

func TestCreateCASRestoreBySHA256LargeFileNoWebFallbackOnPersistentPCFailure(t *testing.T) {
	d := Yun139{Addition: Addition{CASRestoreUsePCHeaders: true}}
	dstDir := &model.Object{ID: "parent-id"}

	webCalls := 0
	pcCreate := func(ctx context.Context, dstDir model.Obj, name string, size int64, fullHash string, fileRenameMode string) (*PersonalUploadResp, []PartInfo, error) {
		return nil, nil, fmt.Errorf("pc down")
	}
	webCreate := func(ctx context.Context, dstDir model.Obj, name string, size int64, fullHash string, fileRenameMode string) (*PersonalUploadResp, []PartInfo, error) {
		webCalls++
		return nil, nil, fmt.Errorf("web should not be used for large files")
	}

	_, err := d.createCASRestoreBySHA256WithPosts(context.Background(), dstDir, "big.mkv", 60*utils.GB, casTestHash, pcCreate, webCreate)
	if err == nil {
		t.Fatal("createCASRestoreBySHA256WithPosts() error = nil, want PC failure propagated")
	}
	if webCalls != 0 {
		t.Fatalf("web create calls = %d, want 0 for files > 50GiB", webCalls)
	}
}

func TestCreateCASRestoreBySHA256SmallFileFallsBackToWebOnPCFailure(t *testing.T) {
	d := Yun139{Addition: Addition{CASRestoreUsePCHeaders: true}}
	dstDir := &model.Object{ID: "parent-id"}

	pcCalls := 0
	webCalls := 0
	pcCreate := func(ctx context.Context, dstDir model.Obj, name string, size int64, fullHash string, fileRenameMode string) (*PersonalUploadResp, []PartInfo, error) {
		pcCalls++
		return nil, nil, fmt.Errorf("pc failure")
	}
	webCreate := func(ctx context.Context, dstDir model.Obj, name string, size int64, fullHash string, fileRenameMode string) (*PersonalUploadResp, []PartInfo, error) {
		webCalls++
		return newUploadResp(true, true), nil, nil
	}

	resp, err := d.createCASRestoreBySHA256WithPosts(context.Background(), dstDir, "small.mkv", 10*utils.GB, casTestHash, pcCreate, webCreate)
	if err != nil {
		t.Fatalf("createCASRestoreBySHA256WithPosts() error = %v", err)
	}
	if pcCalls != 1 {
		t.Fatalf("pc create calls = %d, want 1", pcCalls)
	}
	if webCalls != 1 {
		t.Fatalf("web create calls = %d, want 1 for small-file fallback", webCalls)
	}
	if resp == nil {
		t.Fatal("response is nil")
	}
}
