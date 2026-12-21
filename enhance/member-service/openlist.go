package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// OpenListClient talks to the official OpenList HTTP API. All user management
// goes through this client so the member service never touches OpenList's DB.
type OpenListClient struct {
	base  string
	token string
	http  *http.Client
}

func NewOpenListClient(base, token string) *OpenListClient {
	return &OpenListClient{base: strings.TrimRight(base, "/"), token: token, http: &http.Client{Timeout: 15 * time.Second}}
}

type olResp struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type OLUser struct {
	ID         uint   `json:"id"`
	Username   string `json:"username"`
	Role       int    `json:"role"` // 0 general, 1 guest, 2 admin
	Disabled   bool   `json:"disabled"`
	BasePath   string `json:"base_path"`
	Tags       string `json:"tags"`
	Permission int32  `json:"permission"`
	MaxDevices *int   `json:"max_devices,omitempty"`
}

func (c *OpenListClient) do(method, path string, body any, authHeader string) (json.RawMessage, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, r)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	} else if c.token != "" {
		req.Header.Set("Authorization", c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	var out olResp
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("openlist %s %s: bad response (%d): %s", method, path, resp.StatusCode, string(b))
	}
	if out.Code != 200 {
		return nil, fmt.Errorf("openlist %s %s: %s (code %d)", method, path, out.Message, out.Code)
	}
	return out.Data, nil
}

// Whoami validates the caller's token by asking OpenList itself. This avoids
// duplicating JWT verification and stays correct across OpenList upgrades.
func (c *OpenListClient) Whoami(authHeader string) (*OLUser, error) {
	data, err := c.do(http.MethodGet, "/api/me", nil, authHeader)
	if err != nil {
		return nil, err
	}
	var u OLUser
	if err := json.Unmarshal(data, &u); err != nil {
		return nil, err
	}
	if u.Username == "" {
		return nil, errors.New("empty username from openlist")
	}
	return &u, nil
}

// VerifyPassword checks username/password by attempting a real OpenList login.
func (c *OpenListClient) VerifyPassword(username, password string) (bool, error) {
	_, err := c.do(http.MethodPost, "/api/auth/login", map[string]string{
		"username": username, "password": password,
	}, "")
	if err != nil {
		if strings.Contains(err.Error(), "code 401") || strings.Contains(err.Error(), "Invalid") {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (c *OpenListClient) AdminListUsers() ([]OLUser, error) {
	data, err := c.do(http.MethodGet, "/api/admin/user/list?page=1&per_page=0", nil, "")
	if err != nil {
		return nil, err
	}
	// OpenList returns {"content":[...],"total":n}
	var page struct {
		Content []OLUser `json:"content"`
		Total   int64    `json:"total"`
	}
	if err := json.Unmarshal(data, &page); err != nil {
		return nil, err
	}
	return page.Content, nil
}

func (c *OpenListClient) AdminGetUser(id uint) (*OLUser, error) {
	data, err := c.do(http.MethodGet, "/api/admin/user/get?id="+strconv.FormatUint(uint64(id), 10), nil, "")
	if err != nil {
		return nil, err
	}
	var u OLUser
	if err := json.Unmarshal(data, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

func (c *OpenListClient) AdminCreateUser(u OLUser, password string) error {
	body := map[string]any{
		"username": u.Username, "password": password, "role": 0,
		"base_path": u.BasePath, "tags": u.Tags, "permission": u.Permission,
	}
	_, err := c.do(http.MethodPost, "/api/admin/user/create", body, "")
	return err
}

func (c *OpenListClient) AdminUpdateUser(u OLUser, password string) error {
	body := map[string]any{
		"id": u.ID, "username": u.Username, "base_path": u.BasePath,
		"tags": u.Tags, "permission": u.Permission, "disabled": u.Disabled,
	}
	if u.MaxDevices != nil {
		body["max_devices"] = *u.MaxDevices
	}
	if password != "" {
		body["password"] = password
	}
	_, err := c.do(http.MethodPost, "/api/admin/user/update", body, "")
	return err
}

func (c *OpenListClient) AdminDeleteUsers(ids []uint) error {
	_, err := c.do(http.MethodPost, "/api/admin/user/delete", ids, "")
	return err
}

func (c *OpenListClient) AdminResetPassword(id uint, password string) error {
	_, err := c.do(http.MethodPost, "/api/admin/user/reset_password", map[string]any{
		"id": id, "password": password,
	}, "")
	return err
}

func (c *OpenListClient) AdminSetDisabled(id uint, disabled bool) error {
	u, err := c.AdminGetUser(id)
	if err != nil {
		return err
	}
	u.Disabled = disabled
	return c.AdminUpdateUser(*u, "")
}

// PublicSettings fetches site config so the member service can reuse the site
// name / logo when needed. Failures are non-fatal.
func (c *OpenListClient) PublicSettings() map[string]string {
	data, err := c.do(http.MethodGet, "/api/public/settings", nil, "")
	if err != nil {
		return map[string]string{}
	}
	var m map[string]string
	if json.Unmarshal(data, &m) != nil {
		return map[string]string{}
	}
	return m
}

func (c *OpenListClient) FsList(path string) (json.RawMessage, error) {
	return c.do(http.MethodGet, "/api/fs/list?path="+url.QueryEscape(path)+"&per_page=200", nil, "")
}
