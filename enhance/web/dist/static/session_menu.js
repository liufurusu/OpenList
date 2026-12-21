/* OpenList 会话管理菜单注入（与 alist 原生菜单样式一致） */
(function () {
  'use strict';
  if (window.__openlistSessionMenu) { return; }
  window.__openlistSessionMenu = true;

  var OPEN = false;

  function closeOverlay() {
    var ov = document.getElementById('openlist-session-overlay');
    if (ov) { ov.remove(); }
    OPEN = false;
  }
  window.__closeSessionsOverlay = closeOverlay;

  function openOverlay() {
    if (OPEN) { return; }
    OPEN = true;
    var ov = document.createElement('div');
    ov.id = 'openlist-session-overlay';
    ov.style.cssText = 'position:fixed;top:0;left:0;right:0;bottom:0;z-index:99999;background:rgba(0,0,0,.55);display:flex;align-items:center;justify-content:center;padding:3vh 3vw;';
    ov.addEventListener('click', function (e) { if (e.target === ov) { closeOverlay(); } });

    var frame = document.createElement('iframe');
    frame.src = '/static/session_manager.html';
    frame.setAttribute('title', '会话管理');
    frame.style.cssText = 'width:min(1000px,100%);height:100%;background:transparent;border:none;border-radius:10px;box-shadow:0 16px 60px rgba(0,0,0,.35);';
    ov.appendChild(frame);

    var close = document.createElement('button');
    close.type = 'button';
    close.textContent = '✕';
    close.title = '关闭';
    close.style.cssText = 'position:absolute;top:14px;right:14px;width:34px;height:34px;border:none;border-radius:50%;background:rgba(0,0,0,.45);color:#fff;font-size:16px;cursor:pointer;line-height:1;';
    close.addEventListener('click', closeOverlay);
    ov.appendChild(close);

    document.body.appendChild(ov);

    function onKey(e) {
      if (e.key === 'Escape') { closeOverlay(); }
      document.removeEventListener('keydown', onKey);
    }
    document.addEventListener('keydown', onKey);
  }

  function isSidebarMenu(menu) {
    if (!menu) { return false; }
    var n = 0;
    var links = menu.querySelectorAll('a[href^="/@manage"]');
    for (var i = 0; i < links.length; i++) { n++; }
    // 侧边栏至少包含"个人资料"和"关于"两个 @manage 链接；页面底部"管理"入口只有一个
    return n >= 2;
  }

  function injectMenu() {
    var profiles = document.querySelectorAll('a[href="/@manage"]');
    for (var i = 0; i < profiles.length; i++) {
      var profile = profiles[i];
      var menu = profile.parentElement;
      if (!isSidebarMenu(menu)) { continue; }
      if (menu.querySelector('[data-openlist-session-menu]')) { return true; }
      var item = profile.cloneNode(true);
      item.removeAttribute('href');
      item.setAttribute('data-openlist-session-menu', '1');
      item.style.cursor = 'pointer';
      var spans = item.querySelectorAll('span');
      if (spans.length >= 2) {
        spans[spans.length - 1].textContent = '会话';
      } else {
        item.textContent = '会话';
      }
      item.addEventListener('click', function (e) {
        e.preventDefault();
        e.stopPropagation();
        openOverlay();
      });
      // 插到"关于"之前，紧跟个人资料相关菜单
      var about = menu.querySelector('a[href="/@manage/about"]');
      if (about && about.parentElement === menu) {
        menu.insertBefore(item, about);
      } else {
        menu.appendChild(item);
      }
      return true;
    }
    return false;
  }

  var timer = setInterval(function () {
    if (injectMenu()) { clearInterval(timer); }
  }, 800);
  setTimeout(function () { clearInterval(timer); }, 120000);
})();
