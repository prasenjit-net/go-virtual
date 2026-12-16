// Light, dark or system theme for the docs. It shares the admin UI's
// go-virtual-theme setting (same origin), so choosing a theme in one applies
// to the other. Loaded in <head> so the page never flashes the wrong theme.
(function () {
  var KEY = 'go-virtual-theme';
  var root = document.documentElement;
  var media = window.matchMedia ? window.matchMedia('(prefers-color-scheme: dark)') : null;

  function stored() {
    try {
      var v = localStorage.getItem(KEY);
      if (v === 'light' || v === 'dark' || v === 'system') return v;
    } catch (e) { /* storage blocked: follow the system */ }
    return 'system';
  }

  function apply(mode) {
    var dark = mode === 'dark' || (mode === 'system' && !!media && media.matches);
    root.classList.toggle('dark', dark);
    root.style.colorScheme = dark ? 'dark' : 'light';
  }

  apply(stored());
  if (media) {
    var onChange = function () { if (stored() === 'system') apply('system'); };
    if (media.addEventListener) media.addEventListener('change', onChange); else media.addListener(onChange);
  }
  // Another tab (or the admin UI) changed the setting.
  window.addEventListener('storage', function (e) { if (e.key === KEY) { apply(stored()); mark(); } });

  var ICONS = {
    light: '<circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41"/>',
    system: '<rect x="2" y="3" width="20" height="14" rx="2"/><path d="M8 21h8M12 17v4"/>',
    dark: '<path d="M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z"/>'
  };
  var LABELS = { light: 'Light', system: 'System', dark: 'Dark' };
  var group = null;

  function mark() {
    if (!group) return;
    var mode = stored();
    group.querySelectorAll('button').forEach(function (b) {
      b.setAttribute('aria-pressed', String(b.dataset.mode === mode));
    });
  }

  function build() {
    var bar = document.querySelector('.topbar');
    if (!bar || bar.querySelector('.theme-toggle')) return;
    group = document.createElement('div');
    group.className = 'theme-toggle';
    group.setAttribute('role', 'group');
    group.setAttribute('aria-label', 'Theme');
    ['light', 'system', 'dark'].forEach(function (mode) {
      var b = document.createElement('button');
      b.type = 'button';
      b.dataset.mode = mode;
      b.title = LABELS[mode] + ' theme';
      b.setAttribute('aria-label', LABELS[mode] + ' theme');
      b.innerHTML = '<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' + ICONS[mode] + '</svg>';
      b.addEventListener('click', function () {
        try { localStorage.setItem(KEY, mode); } catch (e) { /* not kept */ }
        apply(mode);
        mark();
      });
      group.appendChild(b);
    });
    bar.appendChild(group);
    mark();
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', build); else build();
})();
