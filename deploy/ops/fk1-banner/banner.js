/* 首页公告：把程序自带的弹窗改成页面顶部横幅，仅在首页显示。
 * 注意：新版前台导航栏是 position:fixed;top:0;z-index:50，横幅必须 fixed 置顶(z-index 更高)
 * 并把导航栏整体下移、给 body 补上等高 padding，否则横幅会被导航栏整个盖住。 */
(function () {
  var KEYBASE = 'fk1_ann_closed_';
  var pending = null;
  var ver = 'v';
  var bar = null;
  var closed = false;

  var CSS = ''
    + '[aria-labelledby="announcement-modal-title"]{display:none!important}'
    + 'div.fixed.inset-0:has([aria-labelledby="announcement-modal-title"]){display:none!important}'
    + '#fk1-ann{position:fixed;top:0;left:0;right:0;z-index:60;display:flex;align-items:flex-start;gap:10px;'
    + 'padding:11px 44px 11px 18px;box-sizing:border-box;width:100%;'
    + 'background-color:var(--ui-bg-elevated,#fff);'
    + 'background-image:linear-gradient(var(--ui-accent-soft,rgba(0,113,227,.14)),var(--ui-accent-soft,rgba(0,113,227,.14)));'
    + 'border-bottom:1px solid var(--ui-border,rgba(0,0,0,.12));'
    + 'box-shadow:0 1px 6px rgba(0,0,0,.06);'
    + 'color:var(--ui-text-primary,#111);font-size:14px;line-height:1.65;'
    + 'font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif}'
    + '#fk1-ann .ico{flex:0 0 auto;display:grid;place-items:center;width:20px;height:20px;margin-top:2px;'
    + 'color:var(--ui-accent,#0071e3)}'
    + '#fk1-ann .body{flex:1 1 auto;min-width:0;overflow-wrap:anywhere}'
    + '#fk1-ann .tag{font-weight:600;margin-right:8px;color:var(--ui-accent,#0071e3)}'
    + '#fk1-ann .txt{display:inline}'
    + '#fk1-ann .txt p{margin:0;display:inline}'
    + '#fk1-ann .txt p+p{margin-left:6px}'
    + '#fk1-ann .txt strong{font-weight:600}'
    + '#fk1-ann .x{position:absolute;right:10px;top:50%;transform:translateY(-50%);'
    + 'width:26px;height:26px;padding:0;border:0;border-radius:50%;background:transparent;'
    + 'color:var(--ui-text-secondary,#888);font-size:19px;line-height:1;cursor:pointer;'
    + 'display:grid;place-items:center;-webkit-appearance:none}'
    + '#fk1-ann .x:hover{background:var(--ui-bg-muted,rgba(0,0,0,.06))}'
    + '@media (max-width:640px){#fk1-ann{font-size:13px;padding:9px 40px 9px 14px;gap:8px}}';

  var ICON = '<svg viewBox="0 0 24 24" width="17" height="17" fill="none" stroke="currentColor"'
    + ' stroke-width="2" stroke-linecap="round" stroke-linejoin="round">'
    + '<path d="m3 11 18-5v12L3 14v-3z"/><path d="M11.6 16.8a3 3 0 1 1-5.8-1.6"/></svg>';

  function addStyle() {
    if (document.getElementById('fk1-ann-css')) return;
    var s = document.createElement('style');
    s.id = 'fk1-ann-css';
    s.textContent = CSS;
    (document.head || document.documentElement).appendChild(s);
  }

  /* 兜底：老浏览器不支持 :has() 时，直接把弹窗的遮罩容器隐藏掉 */
  function hideModal() {
    var d = document.querySelector('[aria-labelledby="announcement-modal-title"]');
    if (!d) return;
    var p = d;
    for (var i = 0; i < 8 && p; i++) {
      if (p.className && String(p.className).indexOf('inset-0') > -1) {
        p.style.setProperty('display', 'none', 'important');
        return;
      }
      p = p.parentElement;
    }
    d.style.setProperty('display', 'none', 'important');
  }

  function sanitize(html) {
    return String(html)
      .replace(/<\s*script[\s\S]*?<\s*\/\s*script\s*>/gi, '')
      .replace(/<\s*iframe[\s\S]*?<\s*\/\s*iframe\s*>/gi, '')
      .replace(/\son[a-z]+\s*=\s*"[^"]*"/gi, '')
      .replace(/\son[a-z]+\s*=\s*'[^']*'/gi, '');
  }

  function pickLang(c) {
    if (!c) return '';
    var order = [document.documentElement.getAttribute('lang') || '', 'zh-CN', 'zh-TW', 'en-US', 'ja'];
    for (var i = 0; i < order.length; i++) {
      if (order[i] && c[order[i]]) return c[order[i]];
    }
    for (var k in c) { if (c[k]) return c[k]; }
    return '';
  }

  function navBar() {
    var n = document.querySelector('#app nav');
    if (!n) n = document.querySelector('nav');
    return n;
  }

  /* 把固定导航栏整体下移横幅高度，并给 body 补等高的上内边距 */
  function syncOffset() {
    if (!bar) return;
    var h = Math.round(bar.getBoundingClientRect().height);
    if (!h) return;
    var n = navBar();
    if (n) {
      if (n.style.getPropertyValue('top') !== h + 'px') n.style.setProperty('top', h + 'px', 'important');
    }
    if (document.body.style.paddingTop !== h + 'px') document.body.style.paddingTop = h + 'px';
  }

  function clearOffset() {
    var n = navBar();
    if (n) n.style.removeProperty('top');
    document.body.style.paddingTop = '';
  }

  function unmount() {
    if (bar && bar.parentNode) bar.parentNode.removeChild(bar);
    bar = null;
    clearOffset();
  }

  function mount() {
    if (bar || closed || !pending || location.pathname !== '/') return;
    bar = document.createElement('div');
    bar.id = 'fk1-ann';
    bar.setAttribute('role', 'region');
    bar.setAttribute('aria-label', '公告');
    bar.innerHTML = '<span class="ico">' + ICON + '</span>'
      + '<div class="body"><span class="tag">公告</span><span class="txt">' + pending + '</span></div>'
      + '<button class="x" type="button" aria-label="关闭公告">\u00d7</button>';
    var x = bar.querySelector('.x');
    x.addEventListener('click', function () {
      closed = true;
      try { sessionStorage.setItem(KEYBASE + ver, '1'); } catch (e) {}
      unmount();
    });
    document.body.appendChild(bar);
    syncOffset();
    /* 字体/图片加载后高度可能变化，补两次校准 */
    setTimeout(syncOffset, 60);
    setTimeout(syncOffset, 400);
  }

  function load() {
    if (!window.fetch) return;
    fetch('/api/v1/public/config', { headers: { Accept: 'application/json' } })
      .then(function (r) { return r.json(); })
      .then(function (j) {
        var a = j && j.data && j.data.announcement;
        if (!a) return;
        ver = String(a.version || 'v');
        try { closed = sessionStorage.getItem(KEYBASE + ver) === '1'; } catch (e) {}
        var html = sanitize(pickLang(a.content)).trim();
        if (!html) return;
        if (!html.replace(/<[^>]*>/g, '').replace(/&nbsp;/g, '').trim()) return;
        pending = html;
        mount();
      })
      .catch(function () {});
  }

  function boot() {
    addStyle();
    hideModal();
    if (window.MutationObserver) {
      new MutationObserver(hideModal).observe(document.documentElement, { childList: true, subtree: true });
    }
    load();
    window.addEventListener('resize', syncOffset);
    window.addEventListener('orientationchange', syncOffset);
    /* SPA 路由切换：离开首页移除横幅，回到首页再挂上；每轮顺带校准偏移 */
    setInterval(function () {
      if (location.pathname !== '/') {
        if (bar) unmount();
      } else if (!bar && !closed && pending) {
        mount();
      } else if (bar) {
        syncOffset();
      }
    }, 600);
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', boot);
  } else {
    boot();
  }
})();
