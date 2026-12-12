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


// Daily report: stream server-parsed field events as NDJSON. The server never
// sends raw model JSON; every line is a small event object. Text is written
// with textContent so model output is never interpreted as HTML.
function reportCSRFToken() {
  try {
    const headers = JSON.parse(document.body.getAttribute('hx-headers') || '{}');
    return headers['X-CSRF-Token'] || '';
  } catch {
    return '';
  }
}

// Elapsed-seconds counter shown while the report is being generated.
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

function startReportStream(url, force) {
  const live = document.getElementById('report-live');
  if (!live) return;
  const status = document.getElementById('report-live-status');
  const hint = document.getElementById('report-live-hint');
  const fields = document.getElementById('report-live-fields');
  const actions = document.getElementById('report-live-actions');
  const score = document.getElementById('report-live-score');
  const learned = document.getElementById('report-live-learned');
  const comment = document.getElementById('report-live-comment');
  const nextStep = document.getElementById('report-live-next-step');
  const recs = document.getElementById('report-live-recommendations');
  const retryButton = live.querySelector('[data-report-retry]');
  const goRecall = document.getElementById('report-live-go-recall');
  const items = [];

  if (status) status.textContent = '系统正在分析今天的学习情况，请稍后……';
  if (status) status.hidden = false;
  if (hint) hint.hidden = false;
  startReportElapsed();
  if (fields) fields.hidden = true;
  if (actions) actions.hidden = true;
  if (retryButton) retryButton.hidden = true;
  if (goRecall) goRecall.hidden = true;
  if (comment) comment.textContent = '';
  if (nextStep) nextStep.textContent = '';
  if (score) score.textContent = '';
  if (learned) learned.textContent = '';
  if (recs) recs.textContent = '';

  const target = force ? url + (url.includes('?') ? '&' : '?') + 'force=1' : url;
  let stopped = false;

  const handle = (line) => {
    let ev;
    try {
      ev = JSON.parse(line);
    } catch {
      return;
    }
    switch (ev.type) {
      case 'score':
        if (score) score.textContent = ev.value ?? 0;
        if (hint) hint.hidden = true;
        hideReportElapsed();
        if (fields) fields.hidden = false;
        break;
      case 'newly_learned_count':
        if (learned) learned.textContent = ev.value ?? 0;
        if (hint) hint.hidden = true;
        hideReportElapsed();
        if (fields) fields.hidden = false;
        break;
      case 'comment_delta':
        if (comment) comment.textContent += ev.text;
        break;
      case 'next_step_delta':
        if (nextStep) nextStep.textContent += ev.text;
        break;
      case 'recommendation_start': {
        const li = document.createElement('li');
        const label = document.createElement('strong');
        label.textContent = (ev.notebook ? ev.notebook + '：' : '') + ev.word;
        const reason = document.createElement('span');
        reason.className = 'report-live-reason';
        li.appendChild(label);
        li.appendChild(reason);
        if (recs) recs.appendChild(li);
        items[ev.index] = { reason };
        break;
      }
      case 'reason_delta': {
        const item = items[ev.index];
        if (item) item.reason.textContent += ev.text;
        break;
      }
      case 'ping': {
        const el = document.getElementById('report-live-elapsed');
        if (el && !el.hidden && typeof ev.elapsed_s === 'number') {
          el.textContent = '已等待 ' + ev.elapsed_s + ' 秒';
        }
        break;
      }
      case 'notice':
        if (status) status.textContent = ev.message;
        break;
      case 'reset':
        if (comment) comment.textContent = '';
        if (nextStep) nextStep.textContent = '';
        if (score) score.textContent = '';
        if (learned) learned.textContent = '';
        if (recs) recs.textContent = '';
        items.length = 0;
        if (fields) fields.hidden = true;
        if (hint) hint.hidden = false;
        startReportElapsed();
        if (actions) actions.hidden = true;
        if (retryButton) retryButton.hidden = true;
        if (goRecall) goRecall.hidden = true;
        if (status) status.textContent = '正在重新分析今天的学习情况…';
        break;
      case 'done':
        stopped = true;
        hideReportElapsed();
        window.location.assign(ev.redirect || live.dataset.doneUrl);
        break;
      case 'insufficient':
        stopped = true;
        if (status) status.textContent = '今天练了 ' + (ev.distinct_words ?? 0) + ' 个词，再练 ' + Math.max(0, (ev.required_words ?? 10) - (ev.distinct_words ?? 0)) + ' 个就能生成报告。';
        if (fields) fields.hidden = true;
        if (hint) hint.hidden = true;
        hideReportElapsed();
        if (actions) actions.hidden = false;
        if (goRecall) goRecall.hidden = false;
        if (retryButton) retryButton.hidden = true;
        break;
      case 'error':
        stopped = true;
        if (status) status.textContent = ev.message || '分析失败了，请再试一次。';
        if (fields) fields.hidden = true;
        if (hint) hint.hidden = true;
        hideReportElapsed();
        if (actions) actions.hidden = false;
        if (retryButton) retryButton.hidden = false;
        if (goRecall) goRecall.hidden = true;
        break;
    }
  };

  const fail = () => {
    if (stopped) return;
    stopped = true;
    if (status) status.textContent = '分析失败了，请再试一次。';
    if (fields) fields.hidden = true;
    if (hint) hint.hidden = true;
    hideReportElapsed();
    if (actions) actions.hidden = false;
    if (retryButton) retryButton.hidden = false;
    if (goRecall) goRecall.hidden = true;
  };

  fetch(target, {
    method: 'POST',
    headers: { 'X-CSRF-Token': reportCSRFToken(), 'Accept': 'application/x-ndjson' },
  }).then((response) => {
    if (!response.ok || !response.body) throw new Error('report stream failed');
    const reader = response.body.getReader();
    const decoder = new TextDecoder();
    let buffer = '';
    const pump = () => reader.read().then(({ done, value }) => {
      if (done) {
        if (!stopped && buffer.trim()) handle(buffer.trim());
        return;
      }
      buffer += decoder.decode(value, { stream: true });
      let newline;
      while (!stopped && (newline = buffer.indexOf('\n')) >= 0) {
        const line = buffer.slice(0, newline).trim();
        buffer = buffer.slice(newline + 1);
        if (line) handle(line);
      }
      if (stopped) {
        reader.cancel().catch(() => {});
        return;
      }
      return pump();
    });
    return pump();
  }).catch(fail);
}

const reportLive = document.getElementById('report-live');
if (reportLive && reportLive.dataset.autostart === '1') {
  startReportStream(reportLive.dataset.streamUrl, false);
}

document.addEventListener('click', (event) => {
  const retry = event.target.closest('[data-report-retry]');
  if (!retry) return;
  const live = document.getElementById('report-live');
  if (live) startReportStream(live.dataset.streamUrl, true);
});

document.addEventListener('submit', (event) => {
  const form = event.target.closest('[data-report-generate]');
  if (!form) return;
  const live = document.getElementById('report-live');
  if (!live) return; // no JS streaming UI: let the plain form POST fall back
  event.preventDefault();
  startReportStream(form.action, form.querySelector('input[name="force"]') !== null);
});
