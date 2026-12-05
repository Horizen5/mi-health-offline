/* ==========================================================================
   自定义下拉选择器（彻底替换原生 <select>）
   --------------------------------------------------------------------------
   原生 <select> 的弹出列表由 Windows 绘制，直角、灰边、系统字体，和这套界面
   完全不搭。这里把原生 select 收进 1px 的透明壳子里（保留 value / option /
   change 全套语义，业务代码一行都不用改），对外只暴露一个圆角浮层菜单。

   用法：
     CSelect.enhance(document.getElementById('date'))
   之后 select 的 innerHTML 变动（换日列表、运动类型追加）、value 赋值
   （sel.value = '2026-12-05'）都会自动同步到按钮文案。
   ========================================================================== */
(function () {
  'use strict';

  const CHEV =
    '<svg class="cv" viewBox="0 0 24 24" aria-hidden="true">' +
    '<path d="M6.5 9.5L12 15L17.5 9.5" fill="none" stroke="currentColor" ' +
    'stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"/></svg>';

  let openCs = null;      // 同一时刻只允许一个菜单展开
  const all = new Set();  // 已增强的实例，主题/尺寸变化时统一收口

  function labelOf(sel) {
    const opt = sel.options[sel.selectedIndex];
    return opt ? (opt.textContent || '').trim() : '';
  }

  function close(cs) {
    if (!cs || !cs.wrap.classList.contains('open')) return;
    cs.wrap.classList.remove('open');
    cs.menu.hidden = true;
    cs.btn.setAttribute('aria-expanded', 'false');
    if (openCs === cs) openCs = null;
  }

  function closeAll() {
    all.forEach(close);
  }

  function build(cs) {
    const sel = cs.sel;
    cs.menu.innerHTML = '';
    cs.menu.hidden = true;
    const frag = document.createDocumentFragment();
    Array.from(sel.options).forEach((opt) => {
      const item = document.createElement('div');
      item.className = 'csopt' + (opt.selected ? ' on' : '') + (opt.disabled ? ' dis' : '');
      item.setAttribute('role', 'option');
      item.setAttribute('aria-selected', opt.selected ? 'true' : 'false');
      item.dataset.v = opt.value;
      item.textContent = (opt.textContent || '').trim();
      frag.appendChild(item);
    });
    cs.menu.appendChild(frag);
    cs.dirty = false;
  }

  function syncLabel(cs) {
    cs.lab.textContent = labelOf(cs.sel);
    // 菜单已建好就顺手更新选中态，省一次重建
    if (!cs.dirty && cs.menu.childElementCount) {
      Array.from(cs.menu.children).forEach((n) => {
        const on = n.dataset.v === cs.sel.value;
        n.classList.toggle('on', on);
        n.setAttribute('aria-selected', on ? 'true' : 'false');
      });
    }
  }

  function place(cs) {
    // 菜单宽度至少与按钮同宽，选项长就自适应撑开，绝不出横向滚动条
    const w = cs.btn.getBoundingClientRect().width;
    cs.menu.style.minWidth = Math.max(96, Math.round(w)) + 'px';
  }

  function open(cs) {
    if (openCs && openCs !== cs) close(openCs);
    if (cs.dirty) build(cs);
    place(cs);
    cs.menu.hidden = false;
    cs.wrap.classList.add('open');
    cs.btn.setAttribute('aria-expanded', 'true');
    openCs = cs;
    const on = cs.menu.querySelector('.csopt.on') || cs.menu.firstElementChild;
    if (on) {
      // 长列表直接定位到当前项，而不是永远从第一项开始
      cs.menu.scrollTop = Math.max(0, on.offsetTop - cs.menu.clientHeight / 2 + on.offsetHeight / 2);
    }
  }

  function pick(cs, v) {
    if (cs.sel.value !== v) {
      cs.sel.value = v;
      cs.sel.dispatchEvent(new Event('change', { bubbles: true }));
    }
    syncLabel(cs);
    close(cs);
  }

  function enhance(sel, opts) {
    if (!sel || sel.__cs) return sel && sel.__cs;
    opts = opts || {};

    const wrap = document.createElement('div');
    wrap.className = 'cs' + (opts.cls ? ' ' + opts.cls : '');

    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'csbtn';
    btn.setAttribute('aria-haspopup', 'listbox');
    btn.setAttribute('aria-expanded', 'false');
    if (sel.title) btn.title = sel.title;
    if (sel.getAttribute('aria-label')) btn.setAttribute('aria-label', sel.getAttribute('aria-label'));

    const lab = document.createElement('span');
    lab.className = 'cslab';
    btn.appendChild(lab);
    btn.insertAdjacentHTML('beforeend', CHEV);

    const menu = document.createElement('div');
    menu.className = 'csmenu';
    menu.setAttribute('role', 'listbox');
    menu.hidden = true;

    sel.parentNode.insertBefore(wrap, sel);
    wrap.appendChild(sel);
    wrap.appendChild(btn);
    wrap.appendChild(menu);

    const cs = { sel, wrap, btn, lab, menu, dirty: true };
    sel.__cs = cs;

    // 业务代码里 sel.value = x 的写法照旧可用，这里挂一层 setter 同步文案
    const proto = Object.getPrototypeOf(sel);
    const desc = Object.getOwnPropertyDescriptor(proto, 'value');
    if (desc && desc.set && desc.get) {
      Object.defineProperty(sel, 'value', {
        configurable: true,
        get() { return desc.get.call(this); },
        set(v) {
          desc.set.call(this, v);
          cs.dirty = true;
          syncLabel(cs);
        },
      });
    }

    // 选项增删（换日列表、运动类型）自动重排
    if (window.MutationObserver) {
      const mo = new MutationObserver(() => {
        cs.dirty = true;
        syncLabel(cs);
      });
      mo.observe(sel, { childList: true, subtree: true, characterData: true });
      cs.mo = mo;
    }

    btn.addEventListener('click', (e) => {
      e.preventDefault();
      e.stopPropagation();
      if (cs.wrap.classList.contains('open')) close(cs);
      else open(cs);
    });

    menu.addEventListener('click', (e) => {
      const item = e.target.closest('.csopt');
      if (!item || item.classList.contains('dis')) return;
      pick(cs, item.dataset.v);
    });

    sel.addEventListener('focus', () => btn.focus({ preventScroll: true }));

    cs.open = () => open(cs);
    cs.close = () => close(cs);
    cs.refresh = () => { cs.dirty = true; syncLabel(cs); };
    syncLabel(cs);           // 菜单首次展开时才真正生成，900 个日期不会拖慢首屏
    all.add(cs);
    return cs;
  }

  // 全局收起：点外面 / 按 Esc / 滚动 / 换主题
  document.addEventListener('mousedown', (e) => {
    if (openCs && !openCs.wrap.contains(e.target)) close(openCs);
  }, true);
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && openCs) {
      e.stopPropagation();
      close(openCs);
    }
  }, true);
  window.addEventListener('resize', () => closeAll(), { passive: true });

  window.CSelect = {
    enhance,
    closeAll,
    refresh(sel) { if (sel && sel.__cs) sel.__cs.refresh(); },
    get open() { return openCs; },
  };
})();
