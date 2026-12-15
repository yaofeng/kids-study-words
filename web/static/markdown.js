// Safe, dependency-free Markdown renderer for the chat assistant. It builds
// DOM nodes with createElement/textContent and never injects raw HTML.
(function (global) {
  "use strict";

  function createEl(tag, className) {
    var el = document.createElement(tag);
    if (className) el.className = className;
    return el;
  }

  function sanitizeHref(raw) {
    if (!raw) return "";
    var url = String(raw).trim();
    if (!url) return "";
    if (url.charAt(0) === "<" && url.charAt(url.length - 1) === ">") {
      url = url.slice(1, -1).trim();
    }
    if (/[\u0000-\u001f\u007f]/.test(url)) return "";
    if (/^(javascript:|data:|vbscript:|file:)/i.test(url)) return "";
    if (/^(https?:\/\/|mailto:|tel:)/i.test(url)) return url;
    if (/^\/(?!\/)/.test(url) || /^#/.test(url)) return url;
    return "";
  }

  function findClosing(text, start, open, close) {
    var depth = 1;
    for (var i = start; i < text.length; i++) {
      if (text[i] === "\\") { i++; continue; }
      if (text[i] === open) depth++;
      else if (text[i] === close) {
        depth--;
        if (depth === 0) return i;
      }
    }
    return -1;
  }

  function findEmphasisClose(text, start, marker, count) {
    for (var i = start; i <= text.length - count; i++) {
      if (text[i] === "\\") { i++; continue; }
      if (text[i] !== marker) continue;
      var run = 0;
      while (text[i + run] === marker) run++;
      if (run < count || i === start) { i += run - 1; continue; }
      if (marker === "_" && i + run < text.length && /[A-Za-z0-9]/.test(text[i + run])) {
        i += run - 1;
        continue;
      }
      return i + (run - count);
    }
    return -1;
  }

  function parseInlineInto(parent, text, allowLinks) {
    var i = 0;
    var buf = "";
    function flush() {
      if (buf) {
        parent.appendChild(document.createTextNode(buf));
        buf = "";
      }
    }
    while (i < text.length) {
      var ch = text[i];
      if (ch === "\\" && i + 1 < text.length) {
        buf += text[i + 1];
        i += 2;
        continue;
      }
      if (ch === "`") {
        var end = text.indexOf("`", i + 1);
        if (end > i) {
          flush();
          var code = createEl("code");
          code.textContent = text.slice(i + 1, end);
          parent.appendChild(code);
          i = end + 1;
          continue;
        }
      }
      if (allowLinks && ch === "[") {
        var close = findClosing(text, i + 1, "[", "]");
        if (close > i && text[close + 1] === "(") {
          var urlClose = findClosing(text, close + 2, "(", ")");
          if (urlClose > close) {
            var label = text.slice(i + 1, close);
            var href = sanitizeHref(text.slice(close + 2, urlClose));
            flush();
            if (href) {
              var a = createEl("a");
              a.setAttribute("href", href);
              a.setAttribute("target", "_blank");
              a.setAttribute("rel", "noopener noreferrer");
              parseInlineInto(a, label, false);
              parent.appendChild(a);
            } else {
              var span = createEl("span");
              parseInlineInto(span, label, false);
              parent.appendChild(span);
            }
            i = urlClose + 1;
            continue;
          }
        }
      }
      if (ch === "*" || ch === "_") {
        if (ch === "_" && i > 0 && /[A-Za-z0-9]/.test(text[i - 1])) {
          buf += ch;
          i++;
          continue;
        }
        var run = 0;
        while (text[i + run] === ch) run++;
        var use = run >= 3 ? 3 : (run >= 2 ? 2 : 1);
        var closeIdx = findEmphasisClose(text, i + use, ch, use);
        if (closeIdx >= 0) {
          flush();
          var inner = text.slice(i + use, closeIdx);
          var node;
          if (use === 3) {
            node = createEl("strong");
            var em = createEl("em");
            parseInlineInto(em, inner, allowLinks);
            node.appendChild(em);
          } else if (use === 2) {
            node = createEl("strong");
            parseInlineInto(node, inner, allowLinks);
          } else {
            node = createEl("em");
            parseInlineInto(node, inner, allowLinks);
          }
          parent.appendChild(node);
          i = closeIdx + use;
          continue;
        }
        buf += text.slice(i, i + run);
        i += run;
        continue;
      }
      if (ch === "\n") {
        flush();
        parent.appendChild(createEl("br"));
        i++;
        continue;
      }
      buf += ch;
      i++;
    }
    flush();
  }

  function listMatch(line) {
    var m = line.match(/^(\s*)([-*+]|\d+[.)])\s+(.*)$/);
    if (!m) return null;
    var marker = m[2];
    return {
      indent: m[1].replace(/\t/g, "    ").length,
      ordered: /\d/.test(marker.charAt(0)),
      content: m[3]
    };
  }

  function isTableDelimiter(line) {
    if (line.indexOf("-") < 0 || line.indexOf("|") < 0) return false;
    var cells = splitTableRow(line);
    if (!cells.length) return false;
    for (var i = 0; i < cells.length; i++) {
      if (!/^:?-{3,}:?$/.test(cells[i].replace(/\s+/g, ""))) return false;
    }
    return true;
  }

  function splitTableRow(line) {
    var trimmed = line.trim();
    if (trimmed.charAt(0) === "|") trimmed = trimmed.slice(1);
    if (trimmed.charAt(trimmed.length - 1) === "|") trimmed = trimmed.slice(0, -1);
    var cells = [];
    var cur = "";
    var escaped = false;
    var inCode = false;
    for (var i = 0; i < trimmed.length; i++) {
      var ch = trimmed[i];
      if (escaped) { cur += ch; escaped = false; continue; }
      if (ch === "\\") { escaped = true; cur += "\\"; continue; }
      if (ch === "`") { inCode = !inCode; cur += ch; continue; }
      if (ch === "|" && !inCode) { cells.push(cur.trim()); cur = ""; continue; }
      cur += ch;
    }
    cells.push(cur.trim());
    return cells;
  }

  function parseAlignments(line, count) {
    var cells = splitTableRow(line);
    var out = [];
    for (var i = 0; i < count; i++) {
      var cell = (cells[i] || "").replace(/\s+/g, "");
      if (/^:-+:$/.test(cell)) out.push("center");
      else if (/^-+:$/.test(cell)) out.push("right");
      else out.push("left");
    }
    return out;
  }

  function buildTable(headers, aligns, rows) {
    var wrap = createEl("div", "chat-table-wrap");
    var table = createEl("table", "chat-table");
    var thead = createEl("thead");
    var headRow = createEl("tr");
    headers.forEach(function (cell, idx) {
      var th = createEl("th", "chat-align-" + aligns[idx]);
      parseInlineInto(th, cell, true);
      headRow.appendChild(th);
    });
    thead.appendChild(headRow);
    table.appendChild(thead);
    if (rows.length) {
      var tbody = createEl("tbody");
      rows.forEach(function (row) {
        var tr = createEl("tr");
        for (var i = 0; i < headers.length; i++) {
          var td = createEl("td", "chat-align-" + aligns[i]);
          parseInlineInto(td, row[i] || "", true);
          tr.appendChild(td);
        }
        tbody.appendChild(tr);
      });
      table.appendChild(tbody);
    }
    wrap.appendChild(table);
    return wrap;
  }

  function startsBlock(lines, idx) {
    var line = lines[idx];
    if (!line || !line.trim()) return true;
    if (/^\s{0,3}(`{3,}|~{3,})/.test(line)) return true;
    if (/^\s{0,3}#{1,6}\s+/.test(line)) return true;
    if (/^\s{0,3}([-*_])(?:\s*\1){2,}\s*$/.test(line)) return true;
    if (/^\s{0,3}>/.test(line)) return true;
    if (listMatch(line)) return true;
    if (line.indexOf("|") >= 0 && idx + 1 < lines.length && isTableDelimiter(lines[idx + 1])) return true;
    return false;
  }

  function parseList(lines, start, container) {
    var first = listMatch(lines[start]);
    var baseIndent = first.indent;
    var root = createEl(first.ordered ? "ol" : "ul");
    container.appendChild(root);
    var stack = [{ indent: baseIndent, list: root, ordered: first.ordered }];
    var i = start;
    while (i < lines.length) {
      var line = lines[i];
      var m = listMatch(line);
      if (m) {
        if (m.indent < baseIndent) break;
        if (m.indent === baseIndent && m.ordered !== first.ordered) break;
        while (stack.length > 1 && m.indent < stack[stack.length - 1].indent) stack.pop();
        var top = stack[stack.length - 1];
        if (m.indent > top.indent && top.list.lastElementChild) {
          if (m.ordered !== top.ordered) {
            // Nested list types are structurally supported by creating a sub-list
            // on the last item; ordered/unordered mixing is rare in chat answers.
          }
          var sub = createEl(m.ordered ? "ol" : "ul");
          top.list.lastElementChild.appendChild(sub);
          stack.push({ indent: m.indent, list: sub, ordered: m.ordered });
          top = stack[stack.length - 1];
        }
        var li = createEl("li");
        parseInlineInto(li, m.content, true);
        top.list.appendChild(li);
        i++;
        continue;
      }
      if (!line.trim()) {
        var j = i + 1;
        while (j < lines.length && !lines[j].trim()) j++;
        if (j < lines.length) {
          var nm = listMatch(lines[j]);
          if (nm && nm.indent >= baseIndent) { i = j; continue; }
        }
        break;
      }
      if (/^\s+/.test(line) && stack[stack.length - 1].list.lastElementChild) {
        var lastLi = stack[stack.length - 1].list.lastElementChild;
        lastLi.appendChild(createEl("br"));
        parseInlineInto(lastLi, line.trim(), true);
        i++;
        continue;
      }
      break;
    }
    return i;
  }

  function parseBlocksInto(container, source) {
    var lines = String(source == null ? "" : source).replace(/\r\n?/g, "\n").split("\n");
    var i = 0;
    while (i < lines.length) {
      var line = lines[i];
      if (!line.trim()) { i++; continue; }

      var fence = line.match(/^\s{0,3}(`{3,}|~{3,})\s*([^\s`]*)\s*$/);
      if (fence) {
        var marker = fence[1];
        var markerChar = marker.charAt(0);
        var fenceLen = marker.length;
        var lang = (fence[2] || "").replace(/[^A-Za-z0-9_+#.-]/g, "");
        i++;
        var codeLines = [];
        while (i < lines.length) {
          var closeRe = new RegExp("^\\s{0,3}" + (markerChar === "`" ? "`" : "~") + "{" + fenceLen + ",}\\s*$");
          if (closeRe.test(lines[i])) { i++; break; }
          codeLines.push(lines[i]);
          i++;
        }
        var pre = createEl("pre", "chat-code");
        var code = createEl("code");
        if (lang) code.className = "language-" + lang;
        code.textContent = codeLines.join("\n");
        pre.appendChild(code);
        container.appendChild(pre);
        continue;
      }

      var heading = line.match(/^\s{0,3}(#{1,6})\s+(.*?)\s*#*\s*$/);
      if (heading) {
        var h = createEl("h" + heading[1].length);
        parseInlineInto(h, heading[2], true);
        container.appendChild(h);
        i++;
        continue;
      }

      if (/^\s{0,3}([-*_])(?:\s*\1){2,}\s*$/.test(line)) {
        container.appendChild(createEl("hr"));
        i++;
        continue;
      }

      if (line.indexOf("|") >= 0 && i + 1 < lines.length && isTableDelimiter(lines[i + 1])) {
        var headers = splitTableRow(line);
        var aligns = parseAlignments(lines[i + 1], headers.length);
        i += 2;
        var rows = [];
        while (i < lines.length && lines[i].trim() && lines[i].indexOf("|") >= 0) {
          rows.push(splitTableRow(lines[i]));
          i++;
        }
        container.appendChild(buildTable(headers, aligns, rows));
        continue;
      }

      if (/^\s{0,3}>/.test(line)) {
        var quoteLines = [];
        while (i < lines.length && /^\s{0,3}>/.test(lines[i])) {
          quoteLines.push(lines[i].replace(/^\s{0,3}>\s?/, ""));
          i++;
        }
        var quote = createEl("blockquote");
        parseBlocksInto(quote, quoteLines.join("\n"));
        container.appendChild(quote);
        continue;
      }

      if (listMatch(line)) {
        i = parseList(lines, i, container);
        continue;
      }

      var pLines = [];
      while (i < lines.length && lines[i].trim() !== "") {
        if (pLines.length > 0 && startsBlock(lines, i)) break;
        pLines.push(lines[i]);
        i++;
      }
      var p = createEl("p");
      for (var j = 0; j < pLines.length; j++) {
        if (j > 0) p.appendChild(createEl("br"));
        parseInlineInto(p, pLines[j], true);
      }
      container.appendChild(p);
    }
  }

  function renderInto(el, source) {
    if (!el) return;
    while (el.firstChild) el.removeChild(el.firstChild);
    parseBlocksInto(el, source);
  }

  var api = { renderInto: renderInto, sanitizeHref: sanitizeHref };
  if (global) global.ChatMarkdown = api;
  if (typeof module !== "undefined" && module.exports) module.exports = api;
})(typeof window !== "undefined" ? window : this);
