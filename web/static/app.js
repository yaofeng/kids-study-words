// Confirm destructive actions marked with data-confirm.
document.addEventListener('click', (event) => {
  const el = event.target.closest('[data-confirm]');
  if (!el) return;
  if (!window.confirm(el.getAttribute('data-confirm'))) {
    event.preventDefault();
    event.stopImmediatePropagation();
  }
});

// Touch-first app: a long press or right click should not open the system
// context menu. Fields keep it so paste still works.
document.addEventListener('contextmenu', (event) => {
  const target = event.target;
  if (target instanceof HTMLElement && target.closest('input, textarea')) return;
  event.preventDefault();
});

// htmx swallows 401 responses; follow the server's redirect instead.
document.addEventListener('htmx:responseError', (event) => {
  const xhr = event.detail.xhr;
  const target = xhr.getResponseHeader('HX-Redirect');
  if (xhr.status === 401 && target) {
    window.location.href = target;
  }
});

// Tick the round timer shown on recall cards.
function formatElapsed(seconds) {
  const h = Math.floor(seconds / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  const s = seconds % 60;
  const mm = String(m).padStart(2, '0');
  const ss = String(s).padStart(2, '0');
  return h > 0 ? h + ':' + mm + ':' + ss : mm + ':' + ss;
}

function updateRoundTimers() {
  const now = Math.floor(Date.now() / 1000);
  document.querySelectorAll('[data-round-timer]').forEach((el) => {
    const start = Number(el.dataset.start);
    if (!Number.isFinite(start) || start <= 0) return;
    el.textContent = formatElapsed(Math.max(0, now - start));
  });
}

updateRoundTimers();
setInterval(updateRoundTimers, 1000);
document.body.addEventListener('htmx:afterSwap', updateRoundTimers);

// Read recall words aloud with the browser's speech synthesis. A card marked
// with data-speak-auto speaks once when it appears; speaker buttons marked with
// data-speak replay their word on demand.
let lastAutoSpokenCard = null;

function speakWord(text) {
  if (!text || !('speechSynthesis' in window)) return;
  window.speechSynthesis.cancel();
  const utterance = new SpeechSynthesisUtterance(text);
  utterance.lang = 'en-US';
  utterance.rate = 0.9;
  window.speechSynthesis.speak(utterance);
}

function autoSpeakRecallCard() {
  const el = document.querySelector('[data-speak-auto]');
  if (!el || el === lastAutoSpokenCard) return;
  lastAutoSpokenCard = el;
  speakWord(el.getAttribute('data-speak-auto'));
}

autoSpeakRecallCard();
document.body.addEventListener('htmx:afterSwap', autoSpeakRecallCard);

document.addEventListener('click', (event) => {
  const btn = event.target.closest('[data-speak]');
  if (btn) speakWord(btn.getAttribute('data-speak'));
});

// Toggle the settings panel on a notebook card.
document.addEventListener('click', (event) => {
  const toggle = event.target.closest('[data-settings-toggle]');
  if (!toggle) return;
  const panel = document.getElementById(toggle.getAttribute('aria-controls'));
  if (!panel) return;
  const opening = panel.hasAttribute('hidden');
  panel.toggleAttribute('hidden', !opening);
  toggle.setAttribute('aria-expanded', String(opening));
});

// Add or remove example sentence rows, keeping field names sequential.
function renumberExamples(list) {
  Array.from(list.querySelectorAll('.example-row')).forEach((row, index) => {
    row.querySelectorAll('input[name^="example_en_"], input[name^="example_zh_"], input[name^="example_source_"]').forEach((input) => {
      input.name = input.name.replace(/_\d+$/, '_' + (index + 1));
    });
  });
}

document.addEventListener('click', (event) => {
  const add = event.target.closest('[data-add-example]');
  if (add) {
    const list = add.parentElement.querySelector('.example-list');
    const max = Number(list.dataset.max || 5);
    if (list.querySelectorAll('.example-row').length >= max) return;
    const tpl = document.getElementById('example-row-template');
    if (!tpl) return;
    list.appendChild(tpl.content.firstElementChild.cloneNode(true));
    renumberExamples(list);
    return;
  }

  const remove = event.target.closest('[data-remove-example]');
  if (remove) {
    const list = remove.closest('.example-list');
    if (list.querySelectorAll('.example-row').length <= 1) {
      list.querySelectorAll('input').forEach((input) => { input.value = ''; });
      return;
    }
    remove.closest('.example-row').remove();
    renumberExamples(list);
  }
});

// Open and close modal dialogs marked with data-open-dialog / data-close-dialog.
document.addEventListener('click', (event) => {
  const opener = event.target.closest('[data-open-dialog]');
  if (opener) {
    const dialog = document.getElementById(opener.getAttribute('data-open-dialog'));
    if (dialog && typeof dialog.showModal === 'function') dialog.showModal();
    return;
  }
  const closer = event.target.closest('[data-close-dialog]');
  if (closer) {
    const dialog = closer.closest('dialog');
    if (dialog) dialog.close();
    return;
  }
  // A click on the backdrop lands on the dialog element itself, outside its box.
  const dialog = event.target;
  if (dialog instanceof HTMLDialogElement && dialog.open) {
    const box = dialog.getBoundingClientRect();
    const outside = event.clientX < box.left || event.clientX > box.right ||
      event.clientY < box.top || event.clientY > box.bottom;
    if (outside) dialog.close();
  }
});

// Show 更多 only when the inline group chips overflow their row.
function updateGroupChips() {
  document.querySelectorAll('[data-group-chips]').forEach((list) => {
    const more = list.parentElement.querySelector('[data-group-more]');
    if (!more) return;
    const overflowing = list.scrollWidth > list.clientWidth + 1;
    more.hidden = !overflowing;
    list.classList.toggle('is-clipped', overflowing);
  });
}

updateGroupChips();
window.addEventListener('load', updateGroupChips);
window.addEventListener('resize', updateGroupChips);

// Submit filter forms when their select changes, without inline handlers.
document.addEventListener('change', (event) => {
  const el = event.target.closest('[data-auto-submit]');
  if (el && el.form) el.form.requestSubmit();
});

// Keep the scope radio in sync with the proficiency select and group boxes.
document.addEventListener('change', (event) => {
  const select = event.target.closest('[data-scope-proficiency]');
  if (select) {
    const radio = select.form.querySelector('input[name="scope"][value="proficiency"]');
    if (radio) radio.checked = true;
  }
  const box = event.target.closest('[data-scope-group]');
  if (box && box.checked) {
    const radio = box.form.querySelector('input[name="scope"][value="groups"]');
    if (radio) radio.checked = true;
  }
});

// Copy a value into the clipboard from a button marked with data-copy.
document.addEventListener('click', async (event) => {
  const btn = event.target.closest('[data-copy]');
  if (!btn) return;
  const input = document.querySelector(btn.getAttribute('data-copy'));
  if (!input) return;
  const text = input.value ?? input.textContent;
  try {
    await navigator.clipboard.writeText(text);
    btn.textContent = '已复制';
  } catch {
    input.focus();
    input.select();
    let copied = false;
    try {
      copied = document.execCommand('copy');
    } catch {
      copied = false;
    }
    btn.textContent = copied ? '已复制' : '复制失败，请手动选择';
  }
});

// The bottom nav's liquid-glass droplet. Tab clicks are full-page navigations,
// and a navigation kills this page — animations included. So the click is held
// while the droplet glides from the current tab to the tapped one (squash and
// stretch), and the navigation commits only once the glide has landed on the
// pixel the next page will render. Skipped — navigating immediately — for
// reduced motion, desktop (md+, where the droplet is hidden), auxiliary
// clicks (middle/modified), and browsers without the Web Animations API.
function glideNavDroplet(nav, toIndex) {
  const droplet = nav.querySelector('.nav-droplet');
  const links = Array.from(nav.querySelectorAll('a'));
  if (!droplet || toIndex < 0 || toIndex >= links.length) return null;
  if (window.matchMedia('(min-width: 768px)').matches) return null;
  if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) return null;
  if (typeof droplet.animate !== 'function') return null;
  const fromIndex = links.indexOf(nav.querySelector('a.is-active'));
  if (fromIndex < 0) return null;
  // Tab pitch: the CSS places droplet slots at this same width apart.
  const step = links[0].getBoundingClientRect().width;
  if (!step) return null;
  return droplet.animate([
    { transform: 'translateX(0px) scale(1, 1)', easing: 'cubic-bezier(.45,.05,.6,.4)' },
    { transform: `translateX(${(toIndex - fromIndex) * step * .38}px) scale(1.18, .86)`, offset: .38, easing: 'cubic-bezier(.3,.5,.5,1)' },
    { transform: `translateX(${(toIndex - fromIndex) * step * .66}px) scale(1.22, .8)`, offset: .66, easing: 'cubic-bezier(.3,.7,.4,1)' },
    { transform: `translateX(${(toIndex - fromIndex) * step * .85}px) scale(.96, 1.05)`, offset: .85, easing: 'cubic-bezier(.35,0,.3,1)' },
    { transform: `translateX(${(toIndex - fromIndex) * step}px) scale(1, 1)` },
  ], { duration: 430, fill: 'forwards' });
}

let navGlideActive = false;

document.addEventListener('click', (event) => {
  const link = event.target.closest('.app-nav a');
  if (!link || link.classList.contains('is-active')) return;
  if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
  if (navGlideActive) {
    // A second click while gliding would race the held navigation.
    event.preventDefault();
    return;
  }
  const nav = link.closest('.app-nav');
  const links = Array.from(nav.querySelectorAll('a'));
  const anim = glideNavDroplet(nav, links.indexOf(link));
  if (!anim) return;
  event.preventDefault();
  navGlideActive = true;
  // fill: forwards keeps the droplet on the tapped tab for the frames between
  // animation end and the page swap, so the next page picks up seamlessly.
  let done = false;
  const go = () => { if (done) return; done = true; window.location.assign(link.href); };
  anim.finished.then(go).catch(go);
  setTimeout(go, 700); // safety net if `finished` never settles (e.g. hidden tab)
});


// Daily report: follow one agent run through the server's SSE endpoint. Every
// event is a small product event; model output never reaches the browser raw,
// and text is written with textContent so it is never interpreted as HTML.
function reportCSRFToken() {
  try {
    const headers = JSON.parse(document.body.getAttribute('hx-headers') || '{}');
    return headers['X-CSRF-Token'] || '';
  } catch {
    return '';
  }
}

// Elapsed-seconds counter shown while a run is live.
let reportElapsedTimer = null;
let reportElapsedStart = 0;

function stopReportElapsed() {
  if (reportElapsedTimer) {
    clearInterval(reportElapsedTimer);
    reportElapsedTimer = null;
  }
}

function startReportElapsed() {
  const el = document.getElementById('report-live-elapsed');
  stopReportElapsed();
  reportElapsedStart = Date.now();
  if (!el) return;
  el.hidden = false;
  el.textContent = '已等待 0 秒';
  reportElapsedTimer = setInterval(() => {
    el.textContent = '已等待 ' + Math.floor((Date.now() - reportElapsedStart) / 1000) + ' 秒';
  }, 1000);
}

function hideReportElapsed() {
  stopReportElapsed();
  const el = document.getElementById('report-live-elapsed');
  if (el) el.hidden = true;
}

function reportLiveElements() {
  const live = document.getElementById('report-live');
  if (!live) return null;
  return {
    live,
    status: document.getElementById('report-live-status'),
    text: document.getElementById('report-process-text'),
    list: document.getElementById('report-process-live'),
    stop: live.querySelector('[data-report-stop]'),
    retry: live.querySelector('[data-report-retry]'),
    goRecall: document.getElementById('report-live-go-recall'),
  };
}

function reportFailureText(ev) {
  switch (ev.code) {
    case 'agent_budget_exceeded':
      return '分析步骤超出上限，本次报告未完成，可重新生成。';
    case 'timeout':
      return '分析超时了，请稍后重新生成报告。';
    case 'canceled':
      return '本次生成已停止。';
    case 'stale_cutoff':
      return '已有更新的报告，本次结果未写入。';
    default:
      return ev.message || '分析失败了，请再试一次。';
  }
}

// reportTimelineItem appends or updates one tool row in the live timeline.
function reportTimelineItem(ui, ev, detail) {
  if (!ui.list) return null;
  let item = null;
  if (ev.call_id) {
    for (const li of ui.list.querySelectorAll('[data-call-id]')) {
      if (li.dataset.callId === ev.call_id) {
        item = {
          li,
          label: li.querySelector('.report-process-label'),
          detail: li.querySelector('.report-process-detail'),
        };
      }
    }
  }
  if (!item) {
    const li = document.createElement('li');
    li.className = 'report-process-item';
    const label = document.createElement('span');
    label.className = 'report-process-label';
    const note = document.createElement('span');
    note.className = 'report-process-detail';
    li.append(label, note);
    if (ev.call_id) li.dataset.callId = ev.call_id;
    ui.list.appendChild(li);
    item = { li, label, detail: note };
  }
  if (ev.tool) item.label.textContent = ev.tool;
  item.detail.textContent = detail || '';
  return item;
}

// reportEvents is the EventSource currently following a run, if any.
let reportEvents = null;

// reportCancelURL derives the stop endpoint from the stream URL of the run
// being followed, so 停止本次生成 can never target a previous run.
function reportCancelURL(streamURL) {
  const match = /^(.*)\/events(?:\?[^#]*)?$/.exec(streamURL || '');
  return match && match[1] ? match[1] + '/cancel' : '';
}

// applyReportCancelURL points the stop button at the run whose stream is now
// being followed. It always rewrites the URL — even over a server-rendered one
// — because a retry starts a new run on the same page.
function applyReportCancelURL(ui, streamURL) {
  if (!ui || !ui.live) return;
  const cancelURL = reportCancelURL(streamURL);
  if (cancelURL) {
    ui.live.dataset.cancelUrl = cancelURL;
  } else {
    clearReportCancelURL(ui);
  }
}

function clearReportCancelURL(ui) {
  if (ui && ui.live) delete ui.live.dataset.cancelUrl;
}

function followReportRun(eventURL) {
  const ui = reportLiveElements();
  if (!ui || !eventURL) return;
  applyReportCancelURL(ui, eventURL);
  if (reportEvents) {
    reportEvents.close();
    reportEvents = null;
  }
  const doneURL = ui.live.dataset.doneUrl || '/reports';
  let terminal = false;
  const es = new EventSource(eventURL);
  reportEvents = es;

  es.onopen = () => {
    if (terminal) return;
    if (ui.status) ui.status.textContent = '正在分析…';
    if (ui.stop) ui.stop.hidden = false;
    startReportElapsed();
  };

  es.onmessage = (message) => {
    if (terminal) return;
    let ev;
    try {
      ev = JSON.parse(message.data);
    } catch {
      return;
    }
    switch (ev.type) {
      case 'run_started':
        if (ui.status) ui.status.textContent = '正在分析…';
        if (ui.stop) ui.stop.hidden = false;
        startReportElapsed();
        break;
      case 'text_delta':
        if (ui.text) {
          ui.text.hidden = false;
          ui.text.textContent += ev.text || '';
          ui.text.scrollTop = ui.text.scrollHeight;
        }
        break;
      case 'tool_call':
        reportTimelineItem(ui, ev, ev.args_summary || '');
        break;
      case 'tool_result': {
        let detail = ev.result_summary || '';
        if (ev.ok === true) detail = detail ? '成功 · ' + detail : '成功';
        if (ev.ok === false) detail = detail ? '失败 · ' + detail : '失败';
        const item = reportTimelineItem(ui, ev, detail);
        if (item) {
          item.li.classList.toggle('is-ok', ev.ok === true);
          item.li.classList.toggle('is-failed', ev.ok === false);
        }
        break;
      }
      case 'report_saved':
        if (ui.status) ui.status.textContent = '报告已保存';
        break;
      case 'done':
        terminal = true;
        es.close();
        reportEvents = null;
        clearReportCancelURL(ui);
        hideReportElapsed();
        if (ui.stop) ui.stop.hidden = true;
        window.location.assign(doneURL);
        break;
      case 'error':
        terminal = true;
        es.close();
        reportEvents = null;
        clearReportCancelURL(ui);
        hideReportElapsed();
        if (ui.stop) ui.stop.hidden = true;
        if (ev.code === 'stale_cutoff') {
          // A newer report exists; show it instead of a failure banner.
          window.location.assign(doneURL);
          return;
        }
        if (ui.status) ui.status.textContent = reportFailureText(ev);
        if (ui.retry) ui.retry.hidden = false;
        break;
    }
  };

  // EventSource reconnects with Last-Event-ID on its own; only surface the
  // interruption. A terminal event always closes the stream first, so this
  // handler cannot resurrect a finished run.
  es.onerror = () => {
    if (terminal) {
      es.close();
      return;
    }
    if (ui.status) ui.status.textContent = '连接中断，正在重连…';
  };
}

// startReportRun asks the server to start or reuse a run, then follows it.
async function startReportRun(startURL, force) {
  const ui = reportLiveElements();
  if (!ui || !startURL) return;
  if (ui.status) ui.status.textContent = '正在分析…';
  if (ui.retry) ui.retry.hidden = true;
  if (ui.goRecall) ui.goRecall.hidden = true;
  startReportElapsed();

  const target = force ? startURL + (startURL.includes('?') ? '&' : '?') + 'force=1' : startURL;
  try {
    const response = await fetch(target, {
      method: 'POST',
      headers: { 'X-CSRF-Token': reportCSRFToken(), 'Accept': 'application/json' },
    });
    if (!response.ok) throw new Error('report start failed');
    const data = await response.json();
    if (data.status === 'unchanged') {
      window.location.assign(data.report_url || ui.live.dataset.doneUrl);
      return;
    }
    if (data.status === 'insufficient') {
      hideReportElapsed();
      clearReportCancelURL(ui);
      if (ui.stop) ui.stop.hidden = true;
      if (ui.status) ui.status.textContent = data.message || '练习的单词还不够生成报告。';
      if (ui.retry) ui.retry.hidden = true;
      if (ui.goRecall) ui.goRecall.hidden = false;
      return;
    }
    if (data.stream_url) {
      // followReportRun rewrites the cancel URL from this run's stream URL,
      // replacing any endpoint left over from the previous run.
      if (ui.stop) ui.stop.hidden = false;
      followReportRun(data.stream_url);
      return;
    }
    window.location.assign(data.report_url || ui.live.dataset.doneUrl);
  } catch {
    hideReportElapsed();
    clearReportCancelURL(ui);
    if (ui.stop) ui.stop.hidden = true;
    if (ui.status) ui.status.textContent = '启动分析失败，请稍后再试。';
    if (ui.retry) ui.retry.hidden = false;
  }
}

const reportLive = document.getElementById('report-live');
if (reportLive) {
  if (reportLive.dataset.eventUrl) {
    followReportRun(reportLive.dataset.eventUrl);
  } else if (reportLive.dataset.autostart === '1') {
    startReportRun(reportLive.dataset.startUrl, false);
  }
}

// A generate/regenerate form posts natively unless the page is already showing
// the live area; then the run is started in place.
document.addEventListener('submit', (event) => {
  const form = event.target.closest('[data-report-start]');
  if (!form) return;
  const ui = reportLiveElements();
  if (!ui) return;
  event.preventDefault();
  const force = form.querySelector('input[name="force"]') !== null;
  startReportRun(form.getAttribute('action'), force);
});

document.addEventListener('click', async (event) => {
  const retry = event.target.closest('[data-report-retry]');
  if (retry) {
    const ui = reportLiveElements();
    if (ui) startReportRun(ui.live.dataset.startUrl, true);
    return;
  }

  const stop = event.target.closest('[data-report-stop]');
  if (!stop) return;
  const ui = reportLiveElements();
  if (!ui || !ui.live.dataset.cancelUrl) return;
  stop.disabled = true;
  try {
    const response = await fetch(ui.live.dataset.cancelUrl, {
      method: 'POST',
      headers: { 'X-CSRF-Token': reportCSRFToken() },
    });
    if (response.ok || response.status === 409) {
      clearReportCancelURL(ui);
      stop.hidden = true;
      hideReportElapsed();
      if (reportEvents) {
        reportEvents.close();
        reportEvents = null;
      }
      if (ui.status) ui.status.textContent = '本次生成已停止。';
    }
  } finally {
    stop.disabled = false;
  }
});

// The report header's 更多 disclosure closes on an outside click or Esc, keeps
// aria-expanded in sync with the open state, and returns focus to the trigger
// when Esc dismisses it. Summary clicks are left to the native toggle.
function closeDetailMenu(menu, returnFocus) {
  if (!menu || !menu.open) return;
  const summary = menu.querySelector('summary');
  menu.open = false;
  if (!summary) return;
  summary.setAttribute('aria-expanded', 'false');
  if (returnFocus) summary.focus();
}

function handleDetailMenuKeydown(event) {
  if (event.key !== 'Escape') return;
  const menus = document.querySelectorAll('[data-detail-menu][open]');
  if (!menus.length) return;
  event.preventDefault();
  menus.forEach((menu) => closeDetailMenu(menu, true));
}

function closeOpenDetailMenus(event) {
  document.querySelectorAll('[data-detail-menu][open]').forEach((menu) => {
    // Clicks inside the panel other than a menu item keep it open; a summary
    // click must fall through to the native details toggle.
    if (menu.contains(event.target) && !event.target.closest('.detail-menu-item')) return;
    // An outside click that takes focus away from the menu sends it back to
    // the trigger, matching Esc.
    closeDetailMenu(menu, !menu.contains(event.target) && menu.contains(document.activeElement));
  });
}

document.querySelectorAll('[data-detail-menu]').forEach((menu) => {
  const summary = menu.querySelector('summary');
  if (!summary) return;
  summary.setAttribute('aria-expanded', menu.open ? 'true' : 'false');
  menu.addEventListener('toggle', () => {
    summary.setAttribute('aria-expanded', menu.open ? 'true' : 'false');
  });
});
document.addEventListener('click', closeOpenDetailMenus);
document.addEventListener('keydown', handleDetailMenuKeydown);

// Multi-child browser preference: store only the active child id per origin
// and account. The server session remains authoritative and re-validates it.
(function childSelection() {
  function storageKey(userId) { return 'study-words.active-child.' + userId; }
  function readStored(userId) {
    try { return window.localStorage.getItem(storageKey(userId)) || ''; } catch (err) { return ''; }
  }
  function writeStored(userId, childId) {
    try { window.localStorage.setItem(storageKey(userId), String(childId)); } catch (err) { /* storage disabled */ }
  }

  const body = document.body;
  const userId = body ? (body.dataset.userId || '') : '';
  const activeChild = body ? (body.dataset.activeChild || '') : '';
  if (userId && activeChild) writeStored(userId, activeChild);

  const picker = document.querySelector('[data-child-select]');
  if (!picker) return;
  const pickerUser = picker.dataset.userId || userId;
  const serverActive = picker.dataset.activeChildId || '0';
  const form = picker.querySelector('[data-child-select-form]');
  if (!form || !pickerUser) return;
  const radios = Array.from(form.querySelectorAll('input[name="child_id"]'));
  form.addEventListener('submit', () => {
    const checked = form.querySelector('input[name="child_id"]:checked');
    if (checked) writeStored(pickerUser, checked.value);
  });
  if (serverActive === '0') {
    const saved = readStored(pickerUser);
    const match = radios.find((radio) => radio.value === saved);
    if (match) {
      match.checked = true;
      if (typeof form.requestSubmit === 'function') form.requestSubmit();
      else form.submit();
    }
  }
})();
