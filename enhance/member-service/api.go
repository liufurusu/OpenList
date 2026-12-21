package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ---------- helpers ----------

func writeResp(w http.ResponseWriter, code int, msg string, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "message": msg, "data": data})
}

func ok(w http.ResponseWriter, data any)        { writeResp(w, 200, "success", data) }
func bad(w http.ResponseWriter, msg string)     { writeResp(w, 400, msg, nil) }
func denied(w http.ResponseWriter, msg string)  { writeResp(w, 403, msg, nil) }
func unauthorized(w http.ResponseWriter, msg string) { writeResp(w, 401, msg, nil) }
func failed(w http.ResponseWriter, msg string)  { writeResp(w, 500, msg, nil) }

func decode(r *http.Request, dst any) error {
	defer r.Body.Close()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	if len(b) == 0 {
		return nil
	}
	return json.Unmarshal(b, dst)
}

func queryInt(r *http.Request, key string, def int) int {
	v := r.URL.Query().Get(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func idsFromBody(r *http.Request) ([]uint, error) {
	b, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	var arr []uint
	if json.Unmarshal(b, &arr) == nil {
		return arr, nil
	}
	var obj struct {
		IDs []uint `json:"ids"`
	}
	if err := json.Unmarshal(b, &obj); err != nil {
		return nil, err
	}
	return obj.IDs, nil
}

func randomCode(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return strings.ToUpper(hex.EncodeToString(b))[:n*2]
}

func durationLabel(days, minutes int) string {
	if days < 0 {
		return "永久"
	}
	if days == 0 && minutes == 0 {
		return "当天24点"
	}
	var p []string
	if days > 0 {
		p = append(p, fmt.Sprintf("%d天", days))
	}
	if minutes > 0 {
		p = append(p, fmt.Sprintf("%d分钟", minutes))
	}
	return strings.Join(p, "")
}

func calcExpire(now time.Time, days, minutes int) *time.Time {
	if days < 0 {
		return nil
	}
	if days == 0 && minutes == 0 {
		t := time.Date(now.Year(), now.Month(), now.Day(), 23, 59, 59, 0, now.Location())
		return &t
	}
	t := now.AddDate(0, 0, days).Add(time.Duration(minutes) * time.Minute)
	return &t
}

func paginate[T any](all []T, r *http.Request) any {
	page := queryInt(r, "page", 1)
	size := queryInt(r, "per_page", 50)
	if page < 1 {
		page = 1
	}
	if size <= 0 {
		size = len(all)
		if size == 0 {
			size = 1
		}
	}
	start := (page - 1) * size
	if start > len(all) {
		start = len(all)
	}
	end := start + size
	if end > len(all) {
		end = len(all)
	}
	content := all[start:end]
	if content == nil {
		content = []T{}
	}
	return map[string]any{"content": content, "total": len(all)}
}

// ---------- auth gates ----------

type ctxKey int
const userCtxKey ctxKey = 1

func (s *Server) withUser(next func(http.ResponseWriter, *http.Request, *OLUser)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, err := s.ol.Whoami(r.Header.Get("Authorization"))
		if err != nil {
			unauthorized(w, "请先登录")
			return
		}
		next(w, r, u)
	}
}

func (s *Server) withAdmin(next func(http.ResponseWriter, *http.Request, *OLUser)) http.HandlerFunc {
	return s.withUser(func(w http.ResponseWriter, r *http.Request, u *OLUser) {
		if u.Role != 2 {
			denied(w, "需要管理员权限")
			return
		}
		next(w, r, u)
	})
}

// ---------- routes ----------

func (s *Server) routes(mux *http.ServeMux) {
	// public
	mux.HandleFunc("GET /api/public/member/config", s.handleMemberConfig)
	mux.HandleFunc("GET /api/public/notice/list", s.handlePublicNotices)
	mux.HandleFunc("GET /api/public/card/validate", s.handleValidateCard)
	mux.HandleFunc("GET /api/public/invite/validate", s.handleValidateInvite)
	mux.HandleFunc("POST /api/public/register", s.handleRegister)
	mux.HandleFunc("GET /uploads/", s.handleUploadedImage)

	// current user
	mux.HandleFunc("GET /api/me", s.withUser(s.handleMe))
	mux.HandleFunc("GET /api/me/profile", s.withUser(s.handleMe))
	mux.HandleFunc("POST /api/me/password", s.withUser(s.handleChangePassword))
	mux.HandleFunc("POST /api/me/card/redeem", s.withUser(s.handleRedeemCard))
	mux.HandleFunc("GET /api/me/ticket", s.withUser(s.handleMyTickets))
	mux.HandleFunc("POST /api/me/ticket", s.withUser(s.handleMyTickets))
	mux.HandleFunc("DELETE /api/me/ticket", s.withUser(s.handleMyTickets))
	mux.HandleFunc("GET /api/me/activity", s.withUser(s.handleMyActivity))
	mux.HandleFunc("GET /api/me/session/list", s.withUser(s.handleMySessions))
	mux.HandleFunc("POST /api/me/session/kick", s.withUser(s.handleMySessionAction))
	mux.HandleFunc("POST /api/me/session/delete", s.withUser(s.handleMySessionAction))
	mux.HandleFunc("POST /api/me/upload/image", s.withUser(s.handleUploadImage))

	// admin - user
	mux.HandleFunc("GET /api/admin/dashboard", s.withAdmin(s.handleDashboard))
	mux.HandleFunc("GET /api/admin/user/list", s.withAdmin(s.handleAdminUserList))
	mux.HandleFunc("POST /api/admin/user/create", s.withAdmin(s.handleAdminUserCreate))
	mux.HandleFunc("POST /api/admin/user/update", s.withAdmin(s.handleAdminUserUpdate))
	mux.HandleFunc("POST /api/admin/user/delete", s.withAdmin(s.handleAdminUserDelete))
	mux.HandleFunc("POST /api/admin/user/batch_extend", s.withAdmin(s.handleBatchExtend))
	mux.HandleFunc("POST /api/admin/user/sync_expiry", s.withAdmin(s.handleSyncExpiry))
	mux.HandleFunc("POST /api/admin/user/reset_password", s.withAdmin(s.handleResetPassword))
	mux.HandleFunc("POST /api/admin/user/set_max_devices", s.withAdmin(s.handleSetMaxDevices))
	mux.HandleFunc("POST /api/admin/user/simulate_login", s.withAdmin(s.handleSimulateLogin))
	mux.HandleFunc("GET /api/admin/user/force_logout", s.withAdmin(s.handleForceLogout))

	// admin - invite / card
	mux.HandleFunc("GET /api/admin/invite/list", s.withAdmin(s.handleInviteList))
	mux.HandleFunc("POST /api/admin/invite/generate", s.withAdmin(s.handleInviteGenerate))
	mux.HandleFunc("POST /api/admin/invite/toggle", s.withAdmin(s.handleInviteToggle))
	mux.HandleFunc("POST /api/admin/invite/update", s.withAdmin(s.handleInviteUpdate))
	mux.HandleFunc("POST /api/admin/invite/delete", s.withAdmin(s.handleInviteDelete))
	mux.HandleFunc("POST /api/admin/invite/rebuild_stats", s.withAdmin(s.handleInviteRebuild))
	mux.HandleFunc("GET /api/admin/card/list", s.withAdmin(s.handleCardList))
	mux.HandleFunc("POST /api/admin/card/generate", s.withAdmin(s.handleCardGenerate))
	mux.HandleFunc("POST /api/admin/card/toggle", s.withAdmin(s.handleCardToggle))
	mux.HandleFunc("POST /api/admin/card/delete", s.withAdmin(s.handleCardDelete))

	// admin - ticket / notice / activity / session
	mux.HandleFunc("GET /api/admin/ticket/list", s.withAdmin(s.handleAdminTicketList))
	mux.HandleFunc("POST /api/admin/ticket/reply", s.withAdmin(s.handleTicketReply))
	mux.HandleFunc("POST /api/admin/ticket/close", s.withAdmin(s.handleTicketClose))
	mux.HandleFunc("POST /api/admin/ticket/delete", s.withAdmin(s.handleTicketDelete))
	mux.HandleFunc("GET /api/admin/notice/list", s.withAdmin(s.handleAdminNoticeList))
	mux.HandleFunc("POST /api/admin/notice/create", s.withAdmin(s.handleNoticeCreate))
	mux.HandleFunc("POST /api/admin/notice/update", s.withAdmin(s.handleNoticeUpdate))
	mux.HandleFunc("POST /api/admin/notice/delete", s.withAdmin(s.handleNoticeDelete))
	mux.HandleFunc("GET /api/admin/activity/list", s.withAdmin(s.handleAdminActivity))
	mux.HandleFunc("GET /api/admin/session/list", s.withAdmin(s.handleAdminSessionList))
	mux.HandleFunc("POST /api/admin/session/kick", s.withAdmin(s.handleAdminSessionKick))
	mux.HandleFunc("POST /api/admin/session/delete", s.withAdmin(s.handleAdminSessionDelete))
	mux.HandleFunc("POST /api/admin/session/clean", s.withAdmin(s.handleAdminSessionClean))
	mux.HandleFunc("POST /api/admin/session/clean_inactive", s.withAdmin(s.handleAdminSessionClean))

	// admin - settings & download stats
	mux.HandleFunc("GET /api/admin/setting/get", s.withAdmin(s.handleSettingGet))
	mux.HandleFunc("GET /api/admin/setting/list", s.withAdmin(s.handleSettingList))
	mux.HandleFunc("POST /api/admin/setting/save", s.withAdmin(s.handleSettingSave))
	for _, k := range []string{
		"set_download_stats", "set_download_limit_switch", "set_download_include_guest",
		"set_download_guest_sameip", "set_download_sign_user", "set_download_ip_limit_switch",
	} {
		key := k
		mux.HandleFunc("POST /api/admin/setting/"+key, s.withAdmin(func(w http.ResponseWriter, r *http.Request, u *OLUser) {
			var body struct{ Value bool `json:"value"` }
			_ = decode(r, &body)
			_ = s.store.SetSettings(map[string]string{key: strconv.FormatBool(body.Value)})
			ok(w, nil)
		}))
	}
	mux.HandleFunc("POST /api/admin/setting/set_download_rate", s.withAdmin(s.handleSettingSave))
	mux.HandleFunc("GET /api/admin/user/download_log", s.withAdmin(s.handleDownloadLog))
	mux.HandleFunc("POST /api/admin/user/download_log/clean", s.withAdmin(s.handleDownloadLogClean))
	mux.HandleFunc("GET /api/admin/user/download_blocked_list", s.withAdmin(func(w http.ResponseWriter, r *http.Request, u *OLUser) {
		ok(w, paginate([]any{}, r))
	}))
	mux.HandleFunc("GET /api/admin/user/download_ip_list", s.withAdmin(s.handleDownloadLog))
	mux.HandleFunc("POST /api/admin/user/download_reset", s.withAdmin(func(w http.ResponseWriter, r *http.Request, u *OLUser) { ok(w, nil) }))
	mux.HandleFunc("POST /api/admin/user/download_bulk_reset", s.withAdmin(func(w http.ResponseWriter, r *http.Request, u *OLUser) { ok(w, nil) }))
	mux.HandleFunc("POST /api/admin/user/download_limit", s.withAdmin(func(w http.ResponseWriter, r *http.Request, u *OLUser) { ok(w, nil) }))
	mux.HandleFunc("POST /api/admin/user/download_bulk_set_limit", s.withAdmin(func(w http.ResponseWriter, r *http.Request, u *OLUser) { ok(w, nil) }))
	mux.HandleFunc("POST /api/admin/user/download_unblock", s.withAdmin(func(w http.ResponseWriter, r *http.Request, u *OLUser) { ok(w, nil) }))

	// internal endpoint used by the optional kernel hook (auth middleware)
	mux.HandleFunc("GET /api/internal/user/status", s.handleInternalUserStatus)
	mux.HandleFunc("POST /api/internal/download/record", s.handleInternalDownloadRecord)

	// Serve our own UI pages (/ and /static/) so the binary works standalone.
	s.registerWebRoutes(mux)

	// everything else is forwarded to the official OpenList, so a single
	// reverse-proxy prefix (/api/me/, /api/admin/, /api/public/) is enough.
	// Exception: "/" itself serves the embedded member center so the binary
	// works standalone (and ServeMux treats "/" as the catch-all).
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			serveEmbeddedFile(w, r, "member_panel.html")
			return
		}
		s.proxyToOpenList(w, r)
	})
}

func (s *Server) proxyToOpenList(w http.ResponseWriter, r *http.Request) {
	req, err := http.NewRequest(r.Method, s.cfg.OpenListURL+r.URL.RequestURI(), r.Body)
	if err != nil {
		failed(w, err.Error())
		return
	}
	for k, vs := range r.Header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		failed(w, "无法连接 OpenList 后端（"+s.cfg.OpenListURL+"）。请先启动 openlist 主程序，或在配置里设置正确的 OPENLIST_URL。")
		return
	}
	defer resp.Body.Close()
	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

// ---------- internal hook support ----------

func (s *Server) handleInternalUserStatus(w http.ResponseWriter, r *http.Request) {
	// This endpoint is only meant to be reached from the local OpenList process.
	// Protect it with a shared secret when exposing the service beyond localhost.
	secret := s.store.GetSetting("internal_hook_secret", "")
	if secret != "" && r.Header.Get("X-Internal-Secret") != secret {
		denied(w, "forbidden")
		return
	}
	username := r.URL.Query().Get("username")
	clientID := r.URL.Query().Get("client_id")
	m := s.store.MemberUser(username)
	expired := m.ExpireAt != nil && time.Now().After(*m.ExpireAt)
	kicked := false
	if clientID != "" {
		for _, d := range s.store.Sessions(username) {
			if d.Key == clientID && d.Inactive {
				kicked = true
			}
		}
	}
	ok(w, map[string]any{"expired": expired, "kicked": kicked})
}

func (s *Server) handleInternalDownloadRecord(w http.ResponseWriter, r *http.Request) {
	secret := s.store.GetSetting("internal_hook_secret", "")
	if secret != "" && r.Header.Get("X-Internal-Secret") != secret {
		denied(w, "forbidden")
		return
	}
	var body struct {
		Username string `json:"username"`
		IP       string `json:"ip"`
		Path     string `json:"path"`
		Name     string `json:"name"`
		Size     int64  `json:"size"`
		PlaySize int64  `json:"play_size"`
	}
	if err := decode(r, &body); err != nil {
		bad(w, err.Error())
		return
	}
	s.store.AddDownload(DownloadLog{
		Username: body.Username, IP: body.IP, Path: body.Path,
		Name: body.Name, Size: body.Size, PlaySize: body.PlaySize, CreatedAt: time.Now(),
	})
	ok(w, nil)
}

// ---------- public handlers ----------

func (s *Server) handleMemberConfig(w http.ResponseWriter, r *http.Request) {
	ok(w, map[string]any{
		"registration_enabled": s.store.GetSetting("member_registration_enabled", boolStr(s.cfg.RegistrationOn)),
		"invite_enabled":       s.store.GetSetting("member_invite_enabled", boolStr(s.cfg.InviteOn)),
		"default_group":        s.cfg.DefaultGroup,
		"site_settings":        s.ol.PublicSettings(),
	})
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func (s *Server) handlePublicNotices(w http.ResponseWriter, r *http.Request) {
	ok(w, paginate(s.store.ListNotices(true), r))
}

func (s *Server) handleValidateCard(w http.ResponseWriter, r *http.Request) {
	c, found := s.store.FindCard(r.URL.Query().Get("code"))
	if !found || !c.IsActive || c.Status != 0 {
		bad(w, "卡密不存在或已被使用")
		return
	}
	ok(w, map[string]any{"valid": true, "duration_label": c.DurationLabel, "group_name": c.GroupName})
}

func (s *Server) handleValidateInvite(w http.ResponseWriter, r *http.Request) {
	c, found := s.store.FindInvite(r.URL.Query().Get("code"))
	if !found || !c.IsActive {
		bad(w, "邀请码不存在或已停用")
		return
	}
	if c.ExpireTime != nil && time.Now().After(*c.ExpireTime) {
		bad(w, "邀请码已过期")
		return
	}
	if c.MaxUses > 0 && c.UsedCount >= c.MaxUses {
		bad(w, "邀请码使用次数已达上限")
		return
	}
	ok(w, map[string]any{"valid": true, "duration_label": c.DurationLabel, "group_name": c.GroupName})
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code     string `json:"code"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decode(r, &body); err != nil {
		bad(w, err.Error())
		return
	}
	if s.store.GetSetting("member_registration_enabled", boolStr(s.cfg.RegistrationOn)) != "true" {
		bad(w, "当前未开放注册")
		return
	}
	if body.Username == "" || len(body.Username) > 32 || len(body.Password) < 6 {
		bad(w, "用户名或密码格式不正确")
		return
	}
	var days, minutes int
	var group, label string
	if card, found := s.store.FindCard(body.Code); found && card.IsActive && card.Status == 0 {
		now := time.Now()
		_ = s.store.UpdateCard(card.ID, func(c *CardCode) {
			c.Status, c.UsedBy, c.UsedTime = 1, body.Username, &now
		})
		days, minutes, group, label = card.DurationDays, card.DurationMinutes, card.GroupName, card.DurationLabel
	} else if inv, found := s.store.FindInvite(body.Code); found && inv.IsActive &&
		(inv.ExpireTime == nil || time.Now().Before(*inv.ExpireTime)) &&
		(inv.MaxUses == 0 || inv.UsedCount < inv.MaxUses) {
		_ = s.store.UpdateInvite(inv.ID, func(c *InviteCode) {
			if c.UsedBy != "" {
				c.UsedBy += ","
			}
			c.UsedBy += body.Username
			c.UsedCount++
		})
		days, minutes, group, label = inv.DurationDays, inv.DurationMinutes, inv.GroupName, inv.DurationLabel
	} else {
		bad(w, "卡密或邀请码无效")
		return
	}
	if group == "" {
		group = s.cfg.DefaultGroup
	}
	exp := calcExpire(time.Now(), days, minutes)
	u := OLUser{Username: body.Username, BasePath: s.cfg.DefaultBasePath, Tags: "group:" + group, Permission: 0}
	if err := s.ol.AdminCreateUser(u, body.Password); err != nil {
		failed(w, "创建用户失败："+err.Error())
		return
	}
	_ = s.store.SetMemberUser(&MemberUser{Username: body.Username, ExpireAt: exp, Group: group})
	s.store.AddActivity(body.Username, "register", "注册成功 "+label)
	s.store.AddLoginLog(body.Username, r.RemoteAddr, true)
	ok(w, map[string]any{"username": body.Username, "duration_label": label, "expire_at": exp})
}

func (s *Server) handleUploadedImage(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(r.URL.Path)
	p := filepath.Join(s.cfg.DataDir, "uploads", name)
	if _, err := os.Stat(p); err != nil {
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, p)
}

// ---------- current user handlers ----------

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request, u *OLUser) {
	m := s.store.MemberUser(u.Username)
	ok(w, map[string]any{
		"id": u.ID, "username": u.Username, "role": u.Role,
		"base_path": u.BasePath, "tags": u.Tags, "permission": u.Permission,
		"expire_at": m.ExpireAt, "notes": m.Notes, "group": m.Group,
		"max_devices": u.MaxDevices,
	})
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request, u *OLUser) {
	var body struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
		Password    string `json:"password"`
	}
	_ = decode(r, &body)
	if body.OldPassword == "" {
		body.OldPassword = body.Password
	}
	if body.NewPassword == "" {
		bad(w, "新密码不能为空")
		return
	}
	good, err := s.ol.VerifyPassword(u.Username, body.OldPassword)
	if err != nil || !good {
		bad(w, "当前密码不正确")
		return
	}
	if err := s.ol.AdminResetPassword(u.ID, body.NewPassword); err != nil {
		failed(w, err.Error())
		return
	}
	s.store.AddActivity(u.Username, "change_password", "")
	ok(w, nil)
}

func (s *Server) handleRedeemCard(w http.ResponseWriter, r *http.Request, u *OLUser) {
	var body struct{ Code string `json:"code"` }
	_ = decode(r, &body)
	c, found := s.store.FindCard(body.Code)
	if !found || !c.IsActive || c.Status != 0 {
		bad(w, "卡密不存在或已被使用")
		return
	}
	now := time.Now()
	base := now
	m := s.store.MemberUser(u.Username)
	if m.ExpireAt != nil && m.ExpireAt.After(now) {
		base = *m.ExpireAt
	}
	exp := calcExpire(base, c.DurationDays, c.DurationMinutes)
	_ = s.store.UpdateCard(c.ID, func(x *CardCode) { x.Status, x.UsedBy, x.UsedTime = 1, u.Username, &now })
	m.ExpireAt = exp
	if c.GroupName != "" {
		m.Group = c.GroupName
	}
	_ = s.store.SetMemberUser(m)
	s.store.AddActivity(u.Username, "redeem_card", body.Code)
	ok(w, map[string]any{"expire_at": exp, "duration_label": c.DurationLabel})
}

func (s *Server) handleMyTickets(w http.ResponseWriter, r *http.Request, u *OLUser) {
	switch r.Method {
	case http.MethodGet:
		ok(w, paginate(s.store.ListTickets(u.Username), r))
	case http.MethodPost:
		var body struct{ Title, Content string }
		_ = decode(r, &body)
		if strings.TrimSpace(body.Title) == "" || strings.TrimSpace(body.Content) == "" {
			bad(w, "标题和内容不能为空")
			return
		}
		t, _ := s.store.AddTicket(Ticket{Username: u.Username, Title: body.Title, Content: body.Content, CreateTime: time.Now()})
		s.store.AddActivity(u.Username, "create_ticket", body.Title)
		ok(w, t)
	case http.MethodDelete:
		ids, err := idsFromBody(r)
		if err != nil {
			bad(w, err.Error())
			return
		}
		kept := s.store.ListTickets(u.Username)
		var del []uint
		for _, t := range kept {
			for _, id := range ids {
				if t.ID == id {
					del = append(del, id)
				}
			}
		}
		_ = s.store.DeleteTickets(del)
		ok(w, nil)
	}
}

func (s *Server) handleMyActivity(w http.ResponseWriter, r *http.Request, u *OLUser) {
	ok(w, paginate(s.store.ListActivities(u.Username, ""), r))
}

func clientID(r *http.Request) string {
	if v := r.Header.Get("Client-Id"); v != "" {
		return v
	}
	return r.UserAgent() + "|" + strings.Split(r.RemoteAddr, ":")[0]
}

func (s *Server) handleMySessions(w http.ResponseWriter, r *http.Request, u *OLUser) {
	key := clientID(r)
	name := r.Header.Get("X-Device-Name")
	if name == "" {
		name = r.UserAgent()
	}
	s.store.RefreshSession(u.Username, key, name, r.UserAgent(), r.RemoteAddr)
	devs := s.store.Sessions(u.Username)
	for i := range devs {
		if !devs[i].Inactive {
			devs[i].Key = ""
		}
	}
	ok(w, paginate(devs, r))
}

func (s *Server) handleMySessionAction(w http.ResponseWriter, r *http.Request, u *OLUser) {
	var body struct {
		Key    string `json:"key"`
		ClientID string `json:"client_id"`
	}
	_ = decode(r, &body)
	key := body.Key
	if key == "" {
		key = body.ClientID
	}
	if key == "" {
		bad(w, "缺少设备标识")
		return
	}
	if strings.HasSuffix(r.URL.Path, "/delete") {
		if !s.cfg.UserCanDeleteDev && s.store.GetSetting("member_user_can_delete_session", "false") != "true" {
			denied(w, "不允许删除设备，只能踢出")
			return
		}
		_ = s.store.DeleteSession(u.Username, key)
	} else {
		_ = s.store.SetSessionInactive(u.Username, key, true)
	}
	ok(w, nil)
}

func (s *Server) handleUploadImage(w http.ResponseWriter, r *http.Request, u *OLUser) {
	dir := filepath.Join(s.cfg.DataDir, "uploads", time.Now().Format("200601"))
	if err := os.MkdirAll(dir, 0755); err != nil {
		failed(w, err.Error())
		return
	}
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		bad(w, err.Error())
		return
	}
	f, hdr, err := r.FormFile("file")
	if err != nil {
		bad(w, err.Error())
		return
	}
	defer f.Close()
	name := fmt.Sprintf("%d-%s", time.Now().UnixNano(), filepath.Base(hdr.Filename))
	out, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		failed(w, err.Error())
		return
	}
	defer out.Close()
	if _, err := io.Copy(out, f); err != nil {
		failed(w, err.Error())
		return
	}
	ok(w, map[string]string{"url": "/uploads/" + time.Now().Format("200601") + "/" + name})
}

// ---------- admin: user ----------

func (s *Server) mergeUsers() ([]map[string]any, error) {
	users, err := s.ol.AdminListUsers()
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(users))
	for _, u := range users {
		m := s.store.MemberUser(u.Username)
		out = append(out, map[string]any{
			"id": u.ID, "username": u.Username, "role": u.Role, "disabled": u.Disabled,
			"base_path": u.BasePath, "tags": u.Tags, "permission": u.Permission,
			"max_devices": u.MaxDevices, "expire_at": m.ExpireAt, "notes": m.Notes,
		})
	}
	return out, nil
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request, u *OLUser) {
	users, _ := s.mergeUsers()
	invites, cards := s.store.ListInvites(), s.store.ListCards()
	ok(w, map[string]any{
		"user_count": len(users), "invite_count": len(invites), "card_count": len(cards),
		"unused_card_count": func() int { n := 0; for _, c := range cards { if c.Status == 0 { n++ } }; return n }(),
	})
}

func (s *Server) handleAdminUserList(w http.ResponseWriter, r *http.Request, u *OLUser) {
	users, err := s.mergeUsers()
	if err != nil {
		failed(w, err.Error())
		return
	}
	q := strings.ToLower(r.URL.Query().Get("q"))
	if q != "" {
		filtered := users[:0]
		for _, x := range users {
			if strings.Contains(strings.ToLower(fmt.Sprint(x["username"])), q) {
				filtered = append(filtered, x)
			}
		}
		users = filtered
	}
	ok(w, paginate(users, r))
}

func (s *Server) handleAdminUserCreate(w http.ResponseWriter, r *http.Request, u *OLUser) {
	var body struct {
		Username   string `json:"username"`
		Password   string `json:"password"`
		BasePath   string `json:"base_path"`
		Tags       string `json:"tags"`
		Permission *int32 `json:"permission"`
		Days       int    `json:"days"`
		Minutes    int    `json:"minutes"`
		Notes      string `json:"notes"`
	}
	_ = decode(r, &body)
	if body.Username == "" || body.Password == "" {
		bad(w, "用户名和密码不能为空")
		return
	}
	if body.BasePath == "" {
		body.BasePath = s.cfg.DefaultBasePath
	}
	perm := int32(0)
	if body.Permission != nil {
		perm = *body.Permission
	}
	days := body.Days
	if days == 0 && body.Minutes == 0 {
		days = s.cfg.DefaultValidDays
	}
	exp := calcExpire(time.Now(), days, body.Minutes)
	ou := OLUser{Username: body.Username, BasePath: body.BasePath, Tags: body.Tags, Permission: perm}
	if err := s.ol.AdminCreateUser(ou, body.Password); err != nil {
		failed(w, err.Error())
		return
	}
	_ = s.store.SetMemberUser(&MemberUser{Username: body.Username, ExpireAt: exp, Notes: body.Notes})
	s.store.AddActivity(u.Username, "create_user", body.Username)
	ok(w, nil)
}

func (s *Server) handleAdminUserUpdate(w http.ResponseWriter, r *http.Request, u *OLUser) {
	var body struct {
		ID         uint   `json:"id"`
		Username   string `json:"username"`
		BasePath   string `json:"base_path"`
		Tags       string `json:"tags"`
		Permission *int32 `json:"permission"`
		Disabled   bool   `json:"disabled"`
		Notes      string `json:"notes"`
		Days       int    `json:"days"`
		Minutes    int    `json:"minutes"`
	}
	_ = decode(r, &body)
	ou, err := s.ol.AdminGetUser(body.ID)
	if err != nil {
		failed(w, err.Error())
		return
	}
	if body.Username != "" {
		ou.Username = body.Username
	}
	if body.BasePath != "" {
		ou.BasePath = body.BasePath
	}
	if body.Tags != "" {
		ou.Tags = body.Tags
	}
	if body.Permission != nil {
		ou.Permission = *body.Permission
	}
	ou.Disabled = body.Disabled
	if err := s.ol.AdminUpdateUser(*ou, ""); err != nil {
		failed(w, err.Error())
		return
	}
	m := s.store.MemberUser(ou.Username)
	if body.Notes != "" {
		m.Notes = body.Notes
	}
	if body.Days != 0 || body.Minutes != 0 {
		m.ExpireAt = calcExpire(time.Now(), body.Days, body.Minutes)
	}
	_ = s.store.SetMemberUser(m)
	ok(w, nil)
}

func (s *Server) handleAdminUserDelete(w http.ResponseWriter, r *http.Request, u *OLUser) {
	ids, err := idsFromBody(r)
	if err != nil {
		bad(w, err.Error())
		return
	}
	if err := s.ol.AdminDeleteUsers(ids); err != nil {
		failed(w, err.Error())
		return
	}
	s.store.AddActivity(u.Username, "delete_user", fmt.Sprint(ids))
	ok(w, nil)
}

func (s *Server) handleBatchExtend(w http.ResponseWriter, r *http.Request, u *OLUser) {
	var body struct {
		IDs     []uint `json:"ids"`
		Days    int    `json:"days"`
		Minutes int    `json:"minutes"`
	}
	_ = decode(r, &body)
	users, err := s.ol.AdminListUsers()
	if err != nil {
		failed(w, err.Error())
		return
	}
	set := map[uint]bool{}
	for _, id := range body.IDs {
		set[id] = true
	}
	n := 0
	for _, ou := range users {
		if len(set) > 0 && !set[ou.ID] {
			continue
		}
		if ou.Role != 0 {
			continue
		}
		m := s.store.MemberUser(ou.Username)
		base := time.Now()
		if m.ExpireAt != nil && m.ExpireAt.After(base) {
			base = *m.ExpireAt
		}
		m.ExpireAt = calcExpire(base, body.Days, body.Minutes)
		_ = s.store.SetMemberUser(m)
		_ = s.ol.AdminSetDisabled(ou.ID, false)
		n++
	}
	ok(w, map[string]int{"affected": n})
}

func (s *Server) handleSyncExpiry(w http.ResponseWriter, r *http.Request, u *OLUser) {
	users, err := s.ol.AdminListUsers()
	if err != nil {
		failed(w, err.Error())
		return
	}
	n := 0
	now := time.Now()
	for _, ou := range users {
		if ou.Role != 0 {
			continue
		}
		m := s.store.MemberUser(ou.Username)
		if m.ExpireAt != nil && now.After(*m.ExpireAt) && !ou.Disabled {
			_ = s.ol.AdminSetDisabled(ou.ID, true)
			n++
		}
	}
	ok(w, map[string]int{"affected": n})
}

func (s *Server) handleResetPassword(w http.ResponseWriter, r *http.Request, u *OLUser) {
	var body struct {
		ID       uint   `json:"id"`
		Password string `json:"password"`
	}
	_ = decode(r, &body)
	if err := s.ol.AdminResetPassword(body.ID, body.Password); err != nil {
		failed(w, err.Error())
		return
	}
	ok(w, nil)
}

func (s *Server) handleSetMaxDevices(w http.ResponseWriter, r *http.Request, u *OLUser) {
	var body struct {
		ID    uint `json:"id"`
		Max   int  `json:"max_devices"`
	}
	_ = decode(r, &body)
	ou, err := s.ol.AdminGetUser(body.ID)
	if err != nil {
		failed(w, err.Error())
		return
	}
	ou.MaxDevices = &body.Max
	err = s.ol.AdminUpdateUser(*ou, "")
	if err != nil {
		failed(w, err.Error())
		return
	}
	ok(w, nil)
}

func (s *Server) handleSimulateLogin(w http.ResponseWriter, r *http.Request, u *OLUser) {
	var body struct {
		ID   uint `json:"id"`
		Fake bool `json:"fake"`
	}
	_ = decode(r, &body)
	ou, err := s.ol.AdminGetUser(body.ID)
	if err != nil {
		failed(w, err.Error())
		return
	}
	s.store.AddLoginLog(ou.Username, "simulated", true)
	ok(w, map[string]any{"username": ou.Username, "simulated": body.Fake})
}

func (s *Server) handleForceLogout(w http.ResponseWriter, r *http.Request, u *OLUser) {
	id := queryInt(r, "id", 0)
	ou, err := s.ol.AdminGetUser(uint(id))
	if err != nil {
		failed(w, err.Error())
		return
	}
	for _, d := range s.store.Sessions(ou.Username) {
		_ = s.store.SetSessionInactive(ou.Username, d.Key, true)
	}
	ok(w, nil)
}

// ---------- admin: invite / card ----------

func (s *Server) handleInviteList(w http.ResponseWriter, r *http.Request, u *OLUser) {
	ok(w, paginate(s.store.ListInvites(), r))
}

func (s *Server) handleInviteGenerate(w http.ResponseWriter, r *http.Request, u *OLUser) {
	var body struct {
		ExpireDays      int    `json:"expire_days"`
		DurationDays    int    `json:"duration_days"`
		DurationMinutes int    `json:"duration_minutes"`
		MaxUses         int    `json:"max_uses"`
		Group           string `json:"group"`
		Label           string `json:"label"`
	}
	_ = decode(r, &body)
	if body.Label == "" {
		body.Label = durationLabel(body.DurationDays, body.DurationMinutes)
	}
	m := InviteCode{
		Code: randomCode(8), CreatedBy: u.Username, CreateTime: time.Now(),
		ExpireDays: body.ExpireDays, DurationDays: body.DurationDays,
		DurationMinutes: body.DurationMinutes, DurationLabel: body.Label,
		GroupName: body.Group, MaxUses: body.MaxUses, IsActive: true,
	}
	if body.ExpireDays > 0 {
		t := time.Now().AddDate(0, 0, body.ExpireDays)
		m.ExpireTime = &t
	}
	saved, err := s.store.AddInvite(m)
	if err != nil {
		failed(w, err.Error())
		return
	}
	s.store.AddActivity(u.Username, "generate_invite", saved.Code)
	ok(w, saved)
}

func (s *Server) handleInviteToggle(w http.ResponseWriter, r *http.Request, u *OLUser) {
	var body struct {
		ID     uint `json:"id"`
		Active bool `json:"is_active"`
	}
	_ = decode(r, &body)
	_ = s.store.UpdateInvite(body.ID, func(c *InviteCode) { c.IsActive = body.Active })
	ok(w, nil)
}

func (s *Server) handleInviteUpdate(w http.ResponseWriter, r *http.Request, u *OLUser) {
	var body struct {
		ID    uint   `json:"id"`
		Group *string `json:"group"`
		Label *string `json:"label"`
	}
	_ = decode(r, &body)
	_ = s.store.UpdateInvite(body.ID, func(c *InviteCode) {
		if body.Group != nil {
			c.GroupName = *body.Group
		}
		if body.Label != nil {
			c.DurationLabel = *body.Label
		}
	})
	ok(w, nil)
}

func (s *Server) handleInviteDelete(w http.ResponseWriter, r *http.Request, u *OLUser) {
	ids, err := idsFromBody(r)
	if err != nil {
		bad(w, err.Error())
		return
	}
	_ = s.store.DeleteInvites(ids)
	ok(w, nil)
}

func (s *Server) handleInviteRebuild(w http.ResponseWriter, r *http.Request, u *OLUser) {
	// used_by CSV is authoritative; recompute used_count from it
	for _, inv := range s.store.ListInvites() {
		n := 0
		if inv.UsedBy != "" {
			n = len(strings.Split(inv.UsedBy, ","))
		}
		id := inv.ID
		_ = s.store.UpdateInvite(id, func(c *InviteCode) { c.UsedCount = n })
	}
	ok(w, nil)
}

func (s *Server) handleCardList(w http.ResponseWriter, r *http.Request, u *OLUser) {
	ok(w, paginate(s.store.ListCards(), r))
}

func (s *Server) handleCardGenerate(w http.ResponseWriter, r *http.Request, u *OLUser) {
	var body struct {
		Count           int    `json:"count"`
		DurationDays    int    `json:"duration_days"`
		DurationMinutes int    `json:"duration_minutes"`
		Group           string `json:"group"`
		Note            string `json:"note"`
	}
	_ = decode(r, &body)
	if body.Count <= 0 || body.Count > 500 {
		bad(w, "生成数量需在 1-500 之间")
		return
	}
	label := durationLabel(body.DurationDays, body.DurationMinutes)
	list := make([]CardCode, 0, body.Count)
	now := time.Now()
	for i := 0; i < body.Count; i++ {
		list = append(list, CardCode{
			Code: randomCode(8), DurationDays: body.DurationDays, DurationMinutes: body.DurationMinutes,
			DurationLabel: label, Status: 0, CreatedBy: u.Username, CreateTime: now,
			Note: body.Note, IsActive: true, GroupName: body.Group,
		})
	}
	if err := s.store.AddCards(list); err != nil {
		failed(w, err.Error())
		return
	}
	s.store.AddActivity(u.Username, "generate_card", fmt.Sprintf("%d 张, %s", body.Count, label))
	ok(w, list)
}

func (s *Server) handleCardToggle(w http.ResponseWriter, r *http.Request, u *OLUser) {
	var body struct {
		ID     uint `json:"id"`
		Active bool `json:"is_active"`
	}
	_ = decode(r, &body)
	_ = s.store.UpdateCard(body.ID, func(c *CardCode) { c.IsActive = body.Active })
	ok(w, nil)
}

func (s *Server) handleCardDelete(w http.ResponseWriter, r *http.Request, u *OLUser) {
	ids, err := idsFromBody(r)
	if err != nil {
		bad(w, err.Error())
		return
	}
	_ = s.store.DeleteCards(ids)
	ok(w, nil)
}

// ---------- admin: ticket / notice / activity / session ----------

func (s *Server) handleAdminTicketList(w http.ResponseWriter, r *http.Request, u *OLUser) {
	ok(w, paginate(s.store.ListTickets(""), r))
}

func (s *Server) handleTicketReply(w http.ResponseWriter, r *http.Request, u *OLUser) {
	var body struct {
		ID     uint   `json:"id"`
		Reply  string `json:"reply"`
	}
	_ = decode(r, &body)
	now := time.Now()
	_ = s.store.UpdateTicket(body.ID, func(t *Ticket) {
		t.Reply, t.ReplyBy, t.ReplyTime, t.Status = body.Reply, u.Username, &now, 1
	})
	ok(w, nil)
}

func (s *Server) handleTicketClose(w http.ResponseWriter, r *http.Request, u *OLUser) {
	var body struct{ ID uint `json:"id"` }
	_ = decode(r, &body)
	_ = s.store.UpdateTicket(body.ID, func(t *Ticket) { t.Status = 2 })
	ok(w, nil)
}

func (s *Server) handleTicketDelete(w http.ResponseWriter, r *http.Request, u *OLUser) {
	ids, err := idsFromBody(r)
	if err != nil {
		bad(w, err.Error())
		return
	}
	_ = s.store.DeleteTickets(ids)
	ok(w, nil)
}

func (s *Server) handleAdminNoticeList(w http.ResponseWriter, r *http.Request, u *OLUser) {
	ok(w, paginate(s.store.ListNotices(false), r))
}

func (s *Server) handleNoticeCreate(w http.ResponseWriter, r *http.Request, u *OLUser) {
	var body struct {
		Title, Content string
		IsTop          bool `json:"is_top"`
	}
	_ = decode(r, &body)
	if strings.TrimSpace(body.Title) == "" {
		bad(w, "标题不能为空")
		return
	}
	n, err := s.store.AddNotice(Notice{Title: body.Title, Content: body.Content, IsActive: true, IsTop: body.IsTop, CreateTime: time.Now(), UpdateTime: time.Now()})
	if err != nil {
		failed(w, err.Error())
		return
	}
	ok(w, n)
}

func (s *Server) handleNoticeUpdate(w http.ResponseWriter, r *http.Request, u *OLUser) {
	var body struct {
		ID       uint   `json:"id"`
		Title    string `json:"title"`
		Content  string `json:"content"`
		IsActive bool   `json:"is_active"`
		IsTop    bool   `json:"is_top"`
	}
	_ = decode(r, &body)
	_ = s.store.UpdateNotice(body.ID, func(n *Notice) {
		if body.Title != "" {
			n.Title = body.Title
		}
		if body.Content != "" {
			n.Content = body.Content
		}
		n.IsActive, n.IsTop, n.UpdateTime = body.IsActive, body.IsTop, time.Now()
	})
	ok(w, nil)
}

func (s *Server) handleNoticeDelete(w http.ResponseWriter, r *http.Request, u *OLUser) {
	ids, err := idsFromBody(r)
	if err != nil {
		bad(w, err.Error())
		return
	}
	_ = s.store.DeleteNotices(ids)
	ok(w, nil)
}

func (s *Server) handleAdminActivity(w http.ResponseWriter, r *http.Request, u *OLUser) {
	ok(w, paginate(s.store.ListActivities(r.URL.Query().Get("username"), r.URL.Query().Get("action")), r))
}

func (s *Server) handleAdminSessionList(w http.ResponseWriter, r *http.Request, u *OLUser) {
	all := []SessionDevice{}
	for username, devs := range s.store.AllSessions() {
		for i := range devs {
			devs[i].Name = username + " / " + devs[i].Name
			all = append(all, devs[i])
		}
	}
	ok(w, paginate(all, r))
}

func (s *Server) handleAdminSessionKick(w http.ResponseWriter, r *http.Request, u *OLUser) {
	var body struct {
		Username string `json:"username"`
		Key      string `json:"key"`
	}
	_ = decode(r, &body)
	_ = s.store.SetSessionInactive(body.Username, body.Key, true)
	ok(w, nil)
}

func (s *Server) handleAdminSessionDelete(w http.ResponseWriter, r *http.Request, u *OLUser) {
	var body struct {
		Username string `json:"username"`
		Key      string `json:"key"`
	}
	_ = decode(r, &body)
	_ = s.store.DeleteSession(body.Username, body.Key)
	ok(w, nil)
}

func (s *Server) handleAdminSessionClean(w http.ResponseWriter, r *http.Request, u *OLUser) {
	cutoff := time.Now().Add(-30 * 24 * time.Hour)
	if strings.HasSuffix(r.URL.Path, "clean_inactive") {
		cutoff = time.Now().Add(-7 * 24 * time.Hour)
	}
	n := 0
	for username := range s.store.AllSessions() {
		for _, d := range s.store.Sessions(username) {
			if d.LastSeen.Before(cutoff) || d.Inactive {
				_ = s.store.DeleteSession(username, d.Key)
				n++
			}
		}
	}
	ok(w, map[string]int{"affected": n})
}

// ---------- admin: settings / download logs ----------

func (s *Server) handleSettingGet(w http.ResponseWriter, r *http.Request, u *OLUser) {
	key := r.URL.Query().Get("key")
	ok(w, map[string]string{"key": key, "value": s.store.GetSetting(key, "")})
}

func (s *Server) handleSettingList(w http.ResponseWriter, r *http.Request, u *OLUser) {
	type item struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	list := []item{}
	for k, v := range s.store.AllSettings() {
		list = append(list, item{k, v})
	}
	ok(w, paginate(list, r))
}

func (s *Server) handleSettingSave(w http.ResponseWriter, r *http.Request, u *OLUser) {
	var body map[string]any
	_ = decode(r, &body)
	vals := map[string]string{}
	for k, v := range body {
		switch x := v.(type) {
		case string:
			vals[k] = x
		case bool:
			vals[k] = strconv.FormatBool(x)
		case float64:
			vals[k] = strconv.FormatInt(int64(x), 10)
		default:
			b, _ := json.Marshal(x)
			vals[k] = string(b)
		}
	}
	_ = s.store.SetSettings(vals)
	ok(w, nil)
}

func (s *Server) handleDownloadLog(w http.ResponseWriter, r *http.Request, u *OLUser) {
	ok(w, paginate(s.store.ListDownloads(r.URL.Query().Get("username")), r))
}

func (s *Server) handleDownloadLogClean(w http.ResponseWriter, r *http.Request, u *OLUser) {
	_ = s.store.ClearDownloads()
	ok(w, nil)
}
