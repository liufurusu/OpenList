/* Member Center: bottom-left FAB + fullscreen drawer.
 * Injected from index.html. Loads the standalone member console in an iframe. */
(function () {
  if (window.__memberPanelInjected) return;
  window.__memberPanelInjected = true;

  var STYLE_ID = 'member-panel-style';
  var FAB_ID = 'member-fab-btn';
  var WRAP_ID = 'member-panel-wrap';
  // 每次更新前端时递增此版本号，强制浏览器绕过旧缓存加载最新面板
  var MP_VERSION = '20260822d';

  function injectStyle() {
    if (document.getElementById(STYLE_ID)) return;
    var style = document.createElement('style');
    style.id = STYLE_ID;
    style.textContent = [
      '#' + FAB_ID + '{position:fixed;left:24px;bottom:24px;z-index:2147483000;width:58px;height:58px;border-radius:50%;border:none;cursor:pointer;background:linear-gradient(135deg,#6366f1,#8b5cf6);color:#fff;display:flex;align-items:center;justify-content:center;box-shadow:0 6px 20px rgba(99,102,241,.45);transition:transform .2s ease,box-shadow .2s ease;-webkit-app-region:no-drag}',
      '#' + FAB_ID + ':hover{transform:scale(1.08);box-shadow:0 8px 28px rgba(99,102,241,.6)}',
      '#' + FAB_ID + ' svg{width:26px;height:26px;fill:currentColor}',
      '.' + 'member-panel-wrap{position:fixed;inset:0;z-index:2147483001;background:rgba(0,0,0,.45);opacity:0;visibility:hidden;transition:opacity .25s ease,visibility .25s ease;-webkit-app-region:no-drag}',
      '.' + 'member-panel-wrap.open{opacity:1;visibility:visible}',
      '.' + 'member-panel-frame{position:absolute;inset:0;width:100%;height:100%;border:none;background:#fff}',
      '@media (prefers-color-scheme:dark){.' + 'member-panel-frame{background:#0f1115}}'
    ].join('\n');
    document.head.appendChild(style);
  }

  function openPanel() {
    injectStyle();
    var wrap = document.getElementById(WRAP_ID);
    if (wrap) {
      wrap.classList.add('open');
      try { localStorage.setItem('memberPanelOpen', '1'); } catch (e) {}
      var frame = wrap.querySelector('iframe');
      if (frame && frame.contentWindow) {
        // 通知面板：被打开/被唤起，恢复上次视图并取消任何最小化状态
        frame.contentWindow.postMessage({ type: 'member-panel-refresh' }, '*');
      }
      return;
    }
    wrap = document.createElement('div');
    wrap.className = 'member-panel-wrap';
    var frame = document.createElement('iframe');
    frame.src = '/static/member_panel.html?v=' + MP_VERSION;
    frame.className = 'member-panel-frame';
    frame.setAttribute('allowfullscreen', 'true');
    wrap.appendChild(frame);
    wrap.addEventListener('click', function (e) { if (e.target === wrap) closePanel(); });
    document.body.appendChild(wrap);
    requestAnimationFrame(function () { wrap.classList.add('open'); });
    try { localStorage.setItem('memberPanelOpen', '1'); } catch (e) {}
  }

  function closePanel(persistent) {
    var wrap = document.getElementById(WRAP_ID);
    if (wrap) wrap.classList.remove('open');
    try {
      if (persistent) localStorage.removeItem('memberPanelOpen');
      else localStorage.setItem('memberPanelOpen', '1');
    } catch (e) {}
  }

  window.addEventListener('message', function (e) {
    if (!e.data) return;
    if (e.data.type === 'member-panel-close') closePanel(true);   // 显式关闭：清掉状态
    else if (e.data.type === 'member-panel-minimize') closePanel(false); // 暂收面板：保留状态，刷新自动重开
  });

  function addFab() {
    // 根路径 / 现在直接展示 OpenList SPA，会员中心需要靠 FAB 跳转。
    // 在 /、/@openlist、/@manage 以及任意 SPA 子页面 都注入 FAB。
    injectStyle();
    if (document.getElementById(FAB_ID)) {
      // FAB 已存在但可能被 SPA 路由变化隐藏，确保仍可见
      var existing = document.getElementById(FAB_ID);
      existing.style.display = 'flex';
      return;
    }
    var p = location.pathname;
    // 根路径直接进 OpenList SPA，且首次访问不要自动重开浮窗
    if (p === '/' || p === '') {
      try {
        // 仅当用户上一次确实打开过面板并显式要求"记住"时才自动重开
        if (localStorage.getItem('memberPanelOpen') === '1' &&
            sessionStorage.getItem('memberPanelAutoOpen') === '1') {
          setTimeout(openPanel, 200);
        }
      } catch (e) {}
      // 仍然往下走，注入 FAB
    }
    var fab = document.createElement('button');
    fab.id = FAB_ID;
    fab.title = '会员中心（点击打开面板）';
    fab.type = 'button';
    fab.setAttribute('aria-label', '会员中心');
    fab.innerHTML = '<svg viewBox="0 0 24 24"><path d="M12 2C8.13 2 5 5.13 5 9c0 5.25 7 13 7 13s7-7.75 7-13c0-3.87-3.13-7-7-7zm0 9.5A2.5 2.5 0 1 1 12 6.5a2.5 2.5 0 0 1 0 5z"/></svg>';
    fab.addEventListener('click', function (e) {
      // 默认行为：真实跳转到独立页面（URL 变化，用户能直接在地址栏看到会员中心）
      // 这样符合"点击 FAB 直接真实跳到到面板"的诉求
      if (e.altKey || e.shiftKey || e.metaKey || e.ctrlKey) {
        // Alt / Shift / Ctrl / Meta 修饰键：保留浮层模式（不离开当前页面）
        return openPanel();
      }
      // 普通点击：跳到独立页面
      try {
        // 记录用户原始 URL，关闭面板时可回到这里
        sessionStorage.setItem('memberPanelPrev', location.href);
        localStorage.setItem('memberPanelPrev', location.href);
        localStorage.setItem('memberPanelOpen', '1'); // 标记面板打开，便于下次刷新自动重开
      } catch (eS) {}
      location.href = '/static/member_panel.html?v=' + MP_VERSION;
    });
    document.body.appendChild(fab);
    // 注意：默认行为 = 不再自动打开会员中心面板。
    // 历史逻辑会在任何路径上若上次面板是"打开/最小化"就 setTimeout(openPanel,200)，
    // 这导致用户在 /、/d/*、/@manage 等页面浏览时被强制拽进会员中心。
    // 现在严格依赖用户主动点 FAB，不做自动重开。若后续需要"自动重开"，
    // 必须由用户显式同意（通过一个长会话级开关），避免默认行为打扰正常浏览。
  }

  // =============== OpenList 登录页注入"登录会员中心"按钮 ===============
  // SPA 的登录卡由 solid-js / naive-ui 渲染，DOM 出现时再注入不会被覆盖。
  function injectLoginEntry() {
    if (window.__memberLoginEntryInjected) return;
    var BTN_ID = 'mp-login-entry';
    function tryAdd() {
      // 已注入就不再重复挂
      if (document.getElementById(BTN_ID)) return;
      // 仅当用户在 OpenList 的登录卡（带"以游客身份浏览"按钮）才显示
      var guestBtn = null;
      var allBtns = document.querySelectorAll('button, a');
      for (var i = 0; i < allBtns.length; i++) {
        var t = (allBtns[i].textContent || '').trim();
        if (!t) continue;
        if (/^(以游客身份浏览|游客访问|Guest|Use Guest|Browse as Guest|以访客身份|Continue as Guest)$/i.test(t)) {
          guestBtn = allBtns[i];
          break;
        }
      }
      if (!guestBtn) return;
      // 仅在 token 缺失时才显示（已登录用户不会看到登录卡，保险起见双检一下）
      var token = '';
      try { token = localStorage.getItem('token') || ''; } catch (eT) {}
      if (token) return;
      var btn = document.createElement('button');
      btn.id = BTN_ID;
      btn.type = 'button';
      btn.className = guestBtn.className || '';
      btn.setAttribute('data-mp-injected', '1');
      // 跟随 OpenList 默认按钮的样式：补一份 minimal 覆盖，避免依赖未定义 class
      btn.style.cssText = 'width:100%;margin-top:8px;display:inline-flex;align-items:center;justify-content:center;gap:6px;padding:10px 14px;border-radius:14px;border:1px solid var(--mp-border,#d4d4d8);background:transparent;color:inherit;cursor:pointer;font-size:14px';
      btn.innerHTML = '<span style="display:inline-flex;align-items:center;justify-content:center;width:18px;height:18px">' +
        '<svg viewBox="0 0 24 24" width="18" height="18" fill="currentColor" aria-hidden="true">' +
        '<path d="M12 2C8.13 2 5 5.13 5 9c0 5.25 7 13 7 13s7-7.75 7-13c0-3.87-3.13-7-7-7zm0 9.5A2.5 2.5 0 1 1 12 6.5a2.5 2.5 0 0 1 0 5z"/></svg></span>' +
        '<span>登录会员中心</span>';
      btn.addEventListener('click', function () {
        try { localStorage.setItem('memberPanelOpen', '1'); } catch (eS) {}
        try {
          sessionStorage.setItem('memberPanelPrev', location.href);
          sessionStorage.setItem('memberPanelAutoOpen', '1');
        } catch (eA) {}
        location.href = '/static/member_panel.html?v=' + MP_VERSION;
      });
      // 插入到"以游客身份浏览"按钮之后；找不到合理插入点则放到父级末尾
      var parent = guestBtn.parentNode;
      if (parent && guestBtn.nextSibling) {
        parent.insertBefore(btn, guestBtn.nextSibling);
      } else if (parent) {
        parent.appendChild(btn);
      }
      // 同时给按钮上方加一行小字说明，避免与原按钮混淆
      if (!document.getElementById('mp-login-entry-hint')) {
        var hint = document.createElement('div');
        hint.id = 'mp-login-entry-hint';
        hint.textContent = '没有 OpenList 账号？也可以直接进入会员中心';
        hint.style.cssText = 'margin-top:10px;text-align:center;font-size:12px;color:var(--mp-muted,#888);opacity:.7';
        btn.parentNode.insertBefore(hint, btn);
      }
    }
    // SPA 重渲染后会被清空，需要持续监听
    function start() {
      var mo = new MutationObserver(function () {
        tryAdd();
      });
      mo.observe(document.body, { childList: true, subtree: true });
      tryAdd();
    }
    if (document.readyState === 'loading') {
      document.addEventListener('DOMContentLoaded', start);
    } else {
      start();
    }
    window.__memberLoginEntryInjected = true;
  }

  // 首次执行（页面加载即挂 FAB / 自动重开面板）
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', addFab);
  } else {
    addFab();
  }

  // 监听 popstate / pushState / replaceState：SPA 内跳转到任意页面后，重新挂载 FAB
  ['pushState', 'replaceState'].forEach(function (k) {
    var orig = history[k];
    history[k] = function () {
      var r = orig.apply(this, arguments);
      try { setTimeout(addFab, 0); } catch (e) {}
      return r;
    };
  });
  window.addEventListener('popstate', function () { try { setTimeout(addFab, 0); } catch (e) {} });

  // =============== 页脚注入"进入会员中心"入口 ===============
  function injectFooterJoinLink() {
    if (window.__memberFooterJoinInjected) return;
    var LINK_ID = 'mp-footer-join';
    function findFooterParent() {
      // 方法1：用 XPath 定位包含"由 OpenList 驱动"的文本节点，再取其父元素
      try {
        var xp = "//*[contains(text(), '由 OpenList 驱动')]";
        var iter = document.evaluate(xp, document.body, null, XPathResult.ORDERED_NODE_ITERATOR_TYPE, null);
        var node;
        while ((node = iter.iterateNext())) {
          var txt = (node.textContent || '').trim();
          if (/由\s+OpenList\s+驱动/i.test(txt) && /管理/.test(txt)) {
            return node;
          }
        }
      } catch (e) {}
      // 方法2：fallback 遍历 body 内所有可见元素
      var all = document.body.querySelectorAll('*');
      var best = null;
      for (var i = 0; i < all.length; i++) {
        var el = all[i];
        if (el.children.length === 0) continue; // 跳过纯文本叶子节点
        var t = (el.textContent || '').trim();
        if (/由\s+OpenList\s+驱动/i.test(t) && /管理/.test(t)) {
          if (!best) best = el;
          // 优先选择更内层的元素
          if (el.children.length < best.children.length) best = el;
        }
      }
      return best;
    }
    function tryAdd() {
      if (document.getElementById(LINK_ID)) return;
      var footerLine = findFooterParent();
      if (!footerLine) return;
      var parent = footerLine.parentNode;
      if (!parent) return;

      var box = document.createElement('a');
      box.id = LINK_ID;
      box.href = '/static/member_panel.html?v=' + MP_VERSION;
      box.textContent = '进入会员中心';
      box.style.cssText = 'display:inline-block;padding:8px 18px;margin-bottom:8px;'
        + 'border:1px solid rgba(0,0,0,0.18);border-radius:8px;'
        + 'background:rgba(99,102,241,0.06);color:#4f46e5;'
        + 'font-size:13px;font-weight:500;text-decoration:none;'
        + 'box-shadow:0 1px 3px rgba(0,0,0,0.05);cursor:pointer;';
      box.onmouseenter = function () {
        box.style.background = 'rgba(99,102,241,0.12)';
        box.style.borderColor = 'rgba(79,70,229,0.35)';
      };
      box.onmouseleave = function () {
        box.style.background = 'rgba(99,102,241,0.06)';
        box.style.borderColor = 'rgba(0,0,0,0.18)';
      };

      var wrapper = document.createElement('div');
      wrapper.style.cssText = 'text-align:center;margin-bottom:6px;';
      wrapper.appendChild(box);

      parent.insertBefore(wrapper, footerLine);
    }
    function start() {
      var mo = new MutationObserver(function () { tryAdd(); });
      mo.observe(document.body, { childList: true, subtree: true });
      tryAdd();
    }
    if (document.readyState === 'loading') {
      document.addEventListener('DOMContentLoaded', start);
    } else {
      start();
    }
    window.__memberFooterJoinInjected = true;
  }

  // 启动注入
  injectLoginEntry();
  injectFooterJoinLink();
})();
