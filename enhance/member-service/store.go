package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// ---------- models ----------

type InviteCode struct {
	ID              uint       `json:"id"`
	Code            string     `json:"code"`
	CreatedBy       string     `json:"created_by"`
	CreateTime      time.Time  `json:"create_time"`
	ExpireDays      int        `json:"expire_days"`
	ExpireTime      *time.Time `json:"expire_time,omitempty"`
	DurationDays    int        `json:"duration_days"`
	DurationMinutes int        `json:"duration_minutes"`
	DurationLabel   string     `json:"duration_label"`
	GroupName       string     `json:"group_name"`
	MaxUses         int        `json:"max_uses"`
	UsedCount       int        `json:"used_count"`
	UsedBy          string     `json:"used_by"`
	IsActive        bool       `json:"is_active"`
}

type CardCode struct {
	ID              uint       `json:"id"`
	Code            string     `json:"code"`
	DurationDays    int        `json:"duration_days"`
	DurationMinutes int        `json:"duration_minutes"`
	DurationLabel   string     `json:"duration_label"`
	Status          int        `json:"status"` // 0 unused, 1 used, 2 disabled
	UsedBy          string     `json:"used_by"`
	UsedTime        *time.Time `json:"used_time,omitempty"`
	CreatedBy       string     `json:"created_by"`
	CreateTime      time.Time  `json:"create_time"`
	Note            string     `json:"note"`
	IsActive        bool       `json:"is_active"`
	GroupName       string     `json:"group_name"`
}

type Ticket struct {
	ID         uint       `json:"id"`
	Username   string     `json:"username"`
	Title      string     `json:"title"`
	Content    string     `json:"content"`
	Reply      string     `json:"reply"`
	ReplyBy    string     `json:"reply_by"`
	ReplyTime  *time.Time `json:"reply_time,omitempty"`
	Status     int        `json:"status"`
	CreateTime time.Time  `json:"create_time"`
}

type Notice struct {
	ID         uint      `json:"id"`
	Title      string    `json:"title"`
	Content    string    `json:"content"`
	IsActive   bool      `json:"is_active"`
	IsTop      bool      `json:"is_top"`
	CreateTime time.Time `json:"create_time"`
	UpdateTime time.Time `json:"update_time"`
}

type UserActivity struct {
	ID         uint      `json:"id"`
	Username   string    `json:"username"`
	Action     string    `json:"action"`
	Detail     string    `json:"detail"`
	CreateTime time.Time `json:"create_time"`
}

type UserLoginLog struct {
	ID        uint      `json:"id"`
	Username  string    `json:"username"`
	LoginIP   string    `json:"login_ip"`
	LoginTime time.Time `json:"login_time"`
	Success   bool      `json:"success"`
}

type MemberUser struct {
	Username   string     `json:"username"`
	ExpireAt   *time.Time `json:"expire_at,omitempty"`
	Notes      string     `json:"notes,omitempty"`
	Group      string     `json:"group,omitempty"`
	MaxDevices *int       `json:"max_devices,omitempty"`
}

type SessionDevice struct {
	Key        string    `json:"key"`
	Name       string    `json:"name"`
	UA         string    `json:"ua"`
	IP         string    `json:"ip"`
	LastSeen   time.Time `json:"last_seen"`
	Inactive   bool      `json:"inactive"`
}

type DownloadLog struct {
	ID        uint      `json:"id"`
	Username  string    `json:"username"`
	IP        string    `json:"ip"`
	Path      string    `json:"path"`
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	PlaySize  int64     `json:"play_size"`
	CreatedAt time.Time `json:"created_at"`
}

type storeData struct {
	NextID      uint                       `json:"next_id"`
	InviteCodes []InviteCode               `json:"invite_codes"`
	CardCodes   []CardCode                 `json:"card_codes"`
	Tickets     []Ticket                   `json:"tickets"`
	Notices     []Notice                   `json:"notices"`
	Activities  []UserActivity             `json:"activities"`
	LoginLogs   []UserLoginLog             `json:"login_logs"`
	Users       map[string]*MemberUser     `json:"users"`
	Sessions    map[string][]SessionDevice `json:"sessions"`
	Downloads   []DownloadLog              `json:"downloads"`
	Settings    map[string]string          `json:"settings"`
}

// Store is an atomically persisted JSON store. All accesses are mutex guarded.
// Data volume is small (codes/tickets/notices), so a full rewrite per mutation
// is acceptable and keeps the service dependency-free.
type Store struct {
	mu   sync.RWMutex
	path string
	d    storeData
}

func OpenStore(path string) (*Store, error) {
	s := &Store{path: path}
	b, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(b, &s.d); err != nil {
			return nil, fmt.Errorf("parse store %s: %w", path, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	s.ensure()
	return s, nil
}

func (s *Store) ensure() {
	if s.d.Users == nil {
		s.d.Users = map[string]*MemberUser{}
	}
	if s.d.Sessions == nil {
		s.d.Sessions = map[string][]SessionDevice{}
	}
	if s.d.Settings == nil {
		s.d.Settings = map[string]string{}
	}
	if s.d.NextID == 0 {
		s.d.NextID = 1
	}
}

func (s *Store) saveLocked() error {
	s.ensure()
	b, err := json.MarshalIndent(s.d, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func (s *Store) nextID() uint {
	id := s.d.NextID
	s.d.NextID++
	return id
}

func (s *Store) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked()
}

func (s *Store) GetSetting(key, def string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if v, ok := s.d.Settings[key]; ok {
		return v
	}
	return def
}

func (s *Store) SetSettings(vals map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range vals {
		s.d.Settings[k] = v
	}
	return s.saveLocked()
}

func (s *Store) AllSettings() map[string]string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]string, len(s.d.Settings))
	for k, v := range s.d.Settings {
		out[k] = v
	}
	return out
}

// ---------- invite codes ----------

func (s *Store) AddInvite(m InviteCode) (InviteCode, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m.ID = s.nextID()
	s.d.InviteCodes = append(s.d.InviteCodes, m)
	err := s.saveLocked()
	return m, err
}

func (s *Store) FindInvite(code string) (InviteCode, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, m := range s.d.InviteCodes {
		if m.Code == code {
			return m, true
		}
	}
	return InviteCode{}, false
}

func (s *Store) UpdateInvite(id uint, fn func(*InviteCode)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.d.InviteCodes {
		if s.d.InviteCodes[i].ID == id {
			fn(&s.d.InviteCodes[i])
			return s.saveLocked()
		}
	}
	return os.ErrNotExist
}

func (s *Store) ListInvites() []InviteCode {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := append([]InviteCode(nil), s.d.InviteCodes...)
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out
}

func (s *Store) DeleteInvites(ids []uint) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	set := map[uint]bool{}
	for _, id := range ids {
		set[id] = true
	}
	kept := s.d.InviteCodes[:0]
	for _, m := range s.d.InviteCodes {
		if !set[m.ID] {
			kept = append(kept, m)
		}
	}
	s.d.InviteCodes = kept
	return s.saveLocked()
}

// ---------- card codes ----------

func (s *Store) AddCards(list []CardCode) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range list {
		list[i].ID = s.nextID()
		s.d.CardCodes = append(s.d.CardCodes, list[i])
	}
	return s.saveLocked()
}

func (s *Store) FindCard(code string) (CardCode, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, m := range s.d.CardCodes {
		if m.Code == code {
			return m, true
		}
	}
	return CardCode{}, false
}

func (s *Store) UpdateCard(id uint, fn func(*CardCode)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.d.CardCodes {
		if s.d.CardCodes[i].ID == id {
			fn(&s.d.CardCodes[i])
			return s.saveLocked()
		}
	}
	return os.ErrNotExist
}

func (s *Store) ListCards() []CardCode {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := append([]CardCode(nil), s.d.CardCodes...)
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out
}

func (s *Store) DeleteCards(ids []uint) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	set := map[uint]bool{}
	for _, id := range ids {
		set[id] = true
	}
	kept := s.d.CardCodes[:0]
	for _, m := range s.d.CardCodes {
		if !set[m.ID] {
			kept = append(kept, m)
		}
	}
	s.d.CardCodes = kept
	return s.saveLocked()
}

// ---------- tickets / notices / activity / logs ----------

func (s *Store) AddTicket(t Ticket) (Ticket, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t.ID = s.nextID()
	s.d.Tickets = append(s.d.Tickets, t)
	err := s.saveLocked()
	return t, err
}

func (s *Store) UpdateTicket(id uint, fn func(*Ticket)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.d.Tickets {
		if s.d.Tickets[i].ID == id {
			fn(&s.d.Tickets[i])
			return s.saveLocked()
		}
	}
	return os.ErrNotExist
}

func (s *Store) ListTickets(username string) []Ticket {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []Ticket{}
	for _, t := range s.d.Tickets {
		if username == "" || t.Username == username {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out
}

func (s *Store) DeleteTickets(ids []uint) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	set := map[uint]bool{}
	for _, id := range ids {
		set[id] = true
	}
	kept := s.d.Tickets[:0]
	for _, t := range s.d.Tickets {
		if !set[t.ID] {
			kept = append(kept, t)
		}
	}
	s.d.Tickets = kept
	return s.saveLocked()
}

func (s *Store) AddNotice(n Notice) (Notice, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n.ID = s.nextID()
	s.d.Notices = append(s.d.Notices, n)
	err := s.saveLocked()
	return n, err
}

func (s *Store) UpdateNotice(id uint, fn func(*Notice)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.d.Notices {
		if s.d.Notices[i].ID == id {
			fn(&s.d.Notices[i])
			return s.saveLocked()
		}
	}
	return os.ErrNotExist
}

func (s *Store) ListNotices(onlyActive bool) []Notice {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []Notice{}
	for _, n := range s.d.Notices {
		if !onlyActive || n.IsActive {
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsTop != out[j].IsTop {
			return out[i].IsTop
		}
		return out[i].ID > out[j].ID
	})
	return out
}

func (s *Store) DeleteNotices(ids []uint) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	set := map[uint]bool{}
	for _, id := range ids {
		set[id] = true
	}
	kept := s.d.Notices[:0]
	for _, n := range s.d.Notices {
		if !set[n.ID] {
			kept = append(kept, n)
		}
	}
	s.d.Notices = kept
	return s.saveLocked()
}

func (s *Store) AddActivity(username, action, detail string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.d.Activities = append(s.d.Activities, UserActivity{
		ID: s.nextID(), Username: username, Action: action, Detail: detail, CreateTime: time.Now(),
	})
	_ = s.saveLocked()
}

func (s *Store) ListActivities(username, action string) []UserActivity {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []UserActivity{}
	for _, a := range s.d.Activities {
		if (username == "" || a.Username == username) && (action == "" || a.Action == action) {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out
}

func (s *Store) AddLoginLog(username, ip string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.d.LoginLogs = append(s.d.LoginLogs, UserLoginLog{
		ID: s.nextID(), Username: username, LoginIP: ip, LoginTime: time.Now(), Success: ok,
	})
	_ = s.saveLocked()
}

func (s *Store) ListLoginLogs(username string) []UserLoginLog {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []UserLoginLog{}
	for _, l := range s.d.LoginLogs {
		if username == "" || l.Username == username {
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out
}

// ---------- member users ----------

func (s *Store) MemberUser(username string) *MemberUser {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if u, ok := s.d.Users[username]; ok {
		cp := *u
		return &cp
	}
	return &MemberUser{Username: username}
}

func (s *Store) SetMemberUser(u *MemberUser) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.d.Users[u.Username] = u
	return s.saveLocked()
}

func (s *Store) AllMemberUsers() []MemberUser {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []MemberUser{}
	for _, u := range s.d.Users {
		out = append(out, *u)
	}
	sort.Slice(out, func(i, j int) bool { return strings.Compare(out[i].Username, out[j].Username) < 0 })
	return out
}

// ---------- sessions ----------

func (s *Store) RefreshSession(username, key, name, ua, ip string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	devs := s.d.Sessions[username]
	for i := range devs {
		if devs[i].Key == key {
			devs[i].Name, devs[i].UA, devs[i].IP, devs[i].LastSeen, devs[i].Inactive = name, ua, ip, time.Now(), false
			s.d.Sessions[username] = devs
			_ = s.saveLocked()
			return
		}
	}
	s.d.Sessions[username] = append(devs, SessionDevice{Key: key, Name: name, UA: ua, IP: ip, LastSeen: time.Now()})
	_ = s.saveLocked()
}

func (s *Store) Sessions(username string) []SessionDevice {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]SessionDevice(nil), s.d.Sessions[username]...)
}

func (s *Store) SetSessionInactive(username, key string, inactive bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.d.Sessions[username] {
		if s.d.Sessions[username][i].Key == key {
			s.d.Sessions[username][i].Inactive = inactive
			return s.saveLocked()
		}
	}
	return os.ErrNotExist
}

func (s *Store) DeleteSession(username, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.d.Sessions[username][:0]
	for _, d := range s.d.Sessions[username] {
		if d.Key != key {
			kept = append(kept, d)
		}
	}
	s.d.Sessions[username] = kept
	return s.saveLocked()
}

// ---------- download logs (populated by the kernel hook) ----------

func (s *Store) AddDownload(l DownloadLog) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l.ID = s.nextID()
	s.d.Downloads = append(s.d.Downloads, l)
	if len(s.d.Downloads) > 20000 { // keep the file small
		s.d.Downloads = s.d.Downloads[len(s.d.Downloads)-10000:]
	}
	_ = s.saveLocked()
}

func (s *Store) AllSessions() map[string][]SessionDevice {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string][]SessionDevice, len(s.d.Sessions))
	for k, v := range s.d.Sessions {
		out[k] = append([]SessionDevice(nil), v...)
	}
	return out
}

func (s *Store) ClearDownloads() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.d.Downloads = nil
	return s.saveLocked()
}

func (s *Store) ListDownloads(username string) []DownloadLog {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []DownloadLog{}
	for _, l := range s.d.Downloads {
		if username == "" || l.Username == username {
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	if len(out) > 500 {
		out = out[:500]
	}
	return out
}
