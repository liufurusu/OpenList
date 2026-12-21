// 2026-08-17: openlist-guangyapan session-kick guard (shared script).
// Loaded via <script> on both index.html (SPA shell) and member_panel.html
// (admin/member jQuery panel). When the auth middleware returns code=401
// the page redirects to /login to clear stale UI state.

(function(){
  if (window.__ol_kicked_guard_loaded__) return;
  window.__ol_kicked_guard_loaded__ = true;

  var FLAG = '__ol_kicked_session_handled__';

  function isLoginApi(url) {
    if (!url) return false;
    return /\/api\/auth\/login(\/hash)?(\?|$|\/)/.test(url) || /\/api\/auth\/login\b/.test(url);
  }
  function shouldHandle(status, url, bodyText) {
    if (status === 401) return !isLoginApi(url);
    // OpenList's backend commonly emits auth-failure as HTTP 200 + body
    // {"code":401,"message":"Session is invalidated, login please"}.
    if (status === 200 && bodyText && !isLoginApi(url)) {
      try {
        var t = String(bodyText).replace(/^\uFEFF/, '');
        if (/["']code["']\s*:\s*401[}\s,]/.test(t.slice(0, 256))) return true;
      } catch(e){}
    }
    return false;
  }
  function isOnLoginPage() {
    var p = location.pathname || '';
    // OpenList 原生登录页 /@login （SPA router 会渲染自己的登录表单）
    if (/(^|\/)@?login(\/|$|\?|#)/.test(p) || /(^|\/)login\b/.test(p)) return true;
    // 会员面板用哈希路由 #/login 切登录视图：当 hash 已包含 login/expired，
    // 或 member_panel 自身被强制切到 hash 登录态时，视作"已在登录页"，
    // 防止 API 401 再次把页面切走造成空白/死循环。
    if (/member_panel(\.html)?(\?|$|#)/.test(p)) {
      var h = (location.hash || '');
      if (/(^|\/)(login|expired)/i.test(h)) return true;
    }
    return false;
  }
  function isMemberPanel() {
    return /member_panel(\.html)?(\?|$|#)/.test(location.pathname || '');
  }
  function redirect() {
    // Already on the login page -> do NOT redirect again. Otherwise an
    // unauthenticated login page that fires API calls (which legitimately
    // return 401 before login) would loop: /login?expired=1 <-> /@login.
    if (isOnLoginPage()) return;
    if (window[FLAG]) return;
    window[FLAG] = Date.now();
    try {
      localStorage.removeItem('token');
      localStorage.removeItem('user');
      localStorage.removeItem('auth');
    } catch(e){}
    try {
      if (sessionStorage) sessionStorage.setItem('ol_kicked_from', location.pathname + location.search + location.hash);
    } catch(e){}
    var target;
    if (isMemberPanel()) {
      // 会员面板：不要跳走。让面板自己用 hash 切到登录视图。
      // 保留当前 pathname（=/static/member_panel.html），仅追加 #/login?expired=1。
      // 这样 member_panel.html 里的 render() 会清掉本地登录态、显示登录表单。
      var here = location.pathname + location.search;
      target = here + '#/login';
    } else if (/^\/ui\//.test(location.pathname)) {
      target = location.origin + location.pathname.replace(/\/ui\/.*$/, '/ui/login');
    } else if (/^\/manage/.test(location.pathname)) {
      target = location.origin + '/manage';
    } else {
      // Use the SPA's real login route '/@login' (not bare '/login'), so that
      // the router treats it as the login page and does NOT re-classify it as
      // a protected page that needs yet another redirect to '/@login'.
      target = location.origin + '/@login';
    }
    try { location.replace(target + (target.indexOf('?')>=0?'&':'?') + 'expired=1'); }
    catch(e){ location.href = target; }
  }

  // fetch
  if (window.fetch && !window.__ol_kicked_fetch_wrapped__) {
    var origFetch = window.fetch.bind(window);
    window.fetch = function(input, init) {
      return origFetch(input, init).then(function(resp){
        var clone = resp.clone();
        return clone.text().then(function(text){
          if (shouldHandle(resp.status, resp.url || '', text)) redirect();
          return resp;
        }, function(){
          if (shouldHandle(resp.status, resp.url || '', '')) redirect();
          return resp;
        });
      });
    };
    window.__ol_kicked_fetch_wrapped__ = true;
  }

  // XHR (jQuery $.ajax fallback)
  if (window.XMLHttpRequest && !window.__ol_kicked_xhr_wrapped__) {
    var origSend = XMLHttpRequest.prototype.send;
    XMLHttpRequest.prototype.send = function() {
      var self = this;
      var onDone = function(){
        try {
          if (self.readyState === 4) {
            var body = '';
            try {
              body = (!self.responseType || self.responseType === '' || self.responseType === 'text') ? (self.responseText || '') : '';
            } catch(e){}
            if (shouldHandle(self.status, self.responseURL || '', body)) redirect();
          }
        } catch(e){}
      };
      if (this.addEventListener) {
        this.addEventListener('loadend', onDone);
        this.addEventListener('error', onDone);
        this.addEventListener('timeout', onDone);
      }
      return origSend.apply(this, arguments);
    };
    window.__ol_kicked_xhr_wrapped__ = true;
  }
})();
