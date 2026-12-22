// idlerthing — a lightweight, self-hosted inventory for hosting services.
// Copyright (C) 2026 AlteredParadox
//
// This program is free software: you can redistribute it and/or modify it
// under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or (at your
// option) any later version.
//
// This program is distributed in the hope that it will be useful, but WITHOUT
// ANY WARRANTY; without even the implied warranty of MERCHANTABILITY or
// FITNESS FOR A PARTICULAR PURPOSE. See the GNU Affero General Public License
// for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program. If not, see <https://www.gnu.org/licenses/>.

// idlerthing app.js — progressive enhancement, no inline scripts (CSP-safe).

// Make table rows with .row-link clickable (except interactive children).
// data-href is always a server-built path (e.g. "/servers/12"), never user
// input — keep it that way, it is assigned straight to location.
document.addEventListener('click', function (e) {
  const row = e.target.closest('tr.row-link');
  if (!row?.dataset.href) return;
  if (e.target.closest('a, button, form, input, select, textarea, details, summary')) return;
  window.location.href = row.dataset.href;
});

// Copy buttons (.copy-btn with data-copy text).
document.addEventListener('click', function (e) {
  const btn = e.target.closest('.copy-btn');
  if (!btn) return;
  const text = btn.dataset.copy || '';
  if (navigator.clipboard?.writeText) {
    navigator.clipboard.writeText(text).then(function () {
      btn.textContent = '✓';
      setTimeout(function () { btn.textContent = '⧉'; }, 1500);
    });
  }
});

// Keep the accent color picker and its hex text field in sync (settings panel).
document.addEventListener('input', function (e) {
  if (e.target.classList.contains('color-swatch')) {
    const text = e.target.closest('.input-group')?.querySelector('input[type="text"]');
    if (text) text.value = e.target.value;
  }
  if (e.target.name === 'accent_color') {
    const picker = e.target.closest('.input-group')?.querySelector('.color-swatch');
    if (picker && /^#[0-9a-fA-F]{6}$/.test(e.target.value)) picker.value = e.target.value;
  }
});

// htmx history snapshots are of the page shell (hx-history-elt in
// layout.html). They used to be of the whole <body>, shell wrapper included,
// and they live in sessionStorage — which outlasts a reload. A tab that was
// open across that change would restore an old snapshot into the shell on
// Back, nesting a page inside the page. Drop the cache once per tab when its
// shape is not the current one; a missing snapshot is just a page load
// (refreshOnHistoryMiss, layout.html). Bump the shape if the history element
// ever changes again.
(() => {
  const shape = 'shell';
  try {
    if (sessionStorage.getItem('idlerthing.history-shape') !== shape) {
      sessionStorage.removeItem('htmx-history-cache');
      sessionStorage.setItem('idlerthing.history-shape', shape);
    }
  } catch (_) { /* no storage, no history cache either */ }
})();

// Settings pop-up. The sidebar link (data-settings-open) fetches the panel
// from GET /settings with htmx into #settings-root and shows it in a modal
// <dialog>; its forms then post with htmx and swap their own part of the
// panel. Without htmx or <dialog> the link stays an ordinary link to the
// /settings page, which renders the same panel inline.
(() => {
  const dialog = document.getElementById('settings-dialog');
  const canPop = dialog && typeof dialog.showModal === 'function' && window.htmx;
  const root = () => document.getElementById('settings-root');
  // Where a text selection drag began: releasing it over the backdrop must
  // not count as a click on the backdrop.
  let pressedOn = null;

  // The panel is fetched fresh each time, so it never shows stale values —
  // and a revealed API token does not linger in the page after closing.
  function emptyPanel() {
    const panel = root();
    if (panel) panel.textContent = '';
  }

  // Bring a freshly swapped-in notice into view; after a rejected save, put
  // the cursor in the first field that needs fixing.
  function reveal() {
    const panel = root();
    const notice = panel?.querySelector('[data-settings-reveal]:not([data-revealed])');
    if (!notice) return;
    notice.dataset.revealed = '';
    notice.scrollIntoView({block: 'nearest'});
    panel.querySelector('[aria-invalid="true"]')?.focus({preventScroll: true});
  }

  // A request made for the panel that cannot be shown in it.
  function forPanel(event) {
    const panel = root();
    const target = event.detail.target;
    return panel && target && (target === panel || panel.contains(target) || panel.contains(event.detail.elt));
  }

  document.addEventListener('click', event => {
    const opener = event.target.closest('[data-settings-open]');
    if (opener) {
      // Leave new-tab/new-window clicks and the no-pop-up case to the link.
      if (!canPop || event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
      event.preventDefault();
      if (!dialog.open) htmx.ajax('GET', opener.getAttribute('href'), {target: '#settings-root', swap: 'innerHTML'});
      return;
    }
    if (dialog?.open && event.target.closest('[data-settings-close]')) dialog.close();
  });

  if (dialog) {
    dialog.addEventListener('pointerdown', event => { pressedOn = event.target; });
    // The panel fills the dialog box, so a click that lands on the dialog
    // element itself is a click on the backdrop.
    dialog.addEventListener('click', event => {
      if (event.target === dialog && pressedOn === dialog) dialog.close();
    });
    dialog.addEventListener('close', emptyPanel);
  }

  // A session that expired answers a panel request with a redirect to the
  // sign-in page, which htmx follows; swapping that page into the panel
  // would be nonsense, so go there for real instead.
  document.addEventListener('htmx:beforeSwap', event => {
    if (!forPanel(event)) return;
    const landed = event.detail.xhr.responseURL;
    if (landed && !new URL(landed).pathname.startsWith('/settings')) {
      event.detail.shouldSwap = false;
      window.location.assign(landed);
    }
  });

  document.addEventListener('htmx:afterSwap', () => {
    const panel = root();
    if (!panel?.firstElementChild) return;
    if (canPop && !dialog.open) dialog.showModal();
    reveal();
  });

  // A failed request (server error, expired form token, no network): if the
  // pop-up never opened, fall back to the page; if it is open, say so in it
  // rather than leave a button that silently did nothing.
  function failed(event) {
    if (!forPanel(event)) return;
    if (canPop && !dialog.open) {
      window.location.assign('/settings');
      return;
    }
    const panel = root();
    panel.querySelector('[data-settings-failed]')?.remove();
    const notice = document.createElement('div');
    notice.className = 'settings-notice settings-notice-err';
    notice.setAttribute('role', 'alert');
    notice.dataset.settingsFailed = '';
    notice.dataset.settingsReveal = '';
    notice.textContent = 'That did not go through. Reload the page and try again.';
    panel.querySelector('.settings-body')?.prepend(notice);
    reveal();
  }
  document.addEventListener('htmx:responseError', failed);
  document.addEventListener('htmx:sendError', failed);
})();

// Customizable grids. Existing server width keys remain compatible; other tables
// get independent keys based on their page, section and column names.
(() => {
  const minWidth = 64;
  const maxWidth = 1600;
  const grids = new Map();
  let columnDrag = null;

  function initGrid(table) {
    const headers = Array.from(table.tHead?.rows[0]?.cells || []);
    if (!headers.length) return;
    const labels = headers.map(header => {
      const copy = header.cloneNode(true);
      copy.querySelectorAll('.arrow, .column-resizer, .column-reorder-handle').forEach(element => element.remove());
      return copy.textContent.replace(/\s+/g, ' ').trim();
    });
    const keys = labels.map((label, index) =>
      headers[index].classList.contains('col-actions') || label.toLowerCase() === 'actions'
        ? 'actions' : label.toLowerCase().replace(/[^a-z0-9]+/g, '_').replace(/^_|_$/g, '') || 'column_' + index);
    // Mini tables previously hid their headings. Make the headers available
    // visually as well so their resize controls can be reached.
    table.tHead.classList.remove('sr-only');

    const serverGrid = table.classList.contains('server-grid-table');
    let wrap = table.parentElement;
    if (!serverGrid && !wrap.classList.contains('resizable-grid-wrap')) {
      const container = document.createElement('div');
      container.className = 'resizable-grid-wrap';
      table.before(container);
      container.appendChild(table);
      wrap = container;
    }
    let reset;
    if (serverGrid) {
      reset = document.getElementById('reset-server-widths');
    } else {
      let tools = wrap.previousElementSibling;
      if (!tools?.hasAttribute('data-grid-tools')) {
        tools = document.createElement('div');
        tools.className = 'grid-tools' + (table.classList.contains('mini') ? ' grid-tools-mini' : '');
        tools.setAttribute('data-grid-tools', '');
        const hint = document.createElement('span');
        hint.className = 'field-hint';
        hint.textContent = 'Drag headers to reorder; drag edges to resize.';
        reset = document.createElement('button');
        reset.type = 'button';
        reset.className = 'btn';
        reset.textContent = 'Reset widths';
        tools.append(hint, reset);
        wrap.before(tools);
      } else {
        reset = tools.querySelector('button');
      }
    }
    if (!reset) return;
    reset.disabled = false;
    const tools = reset.closest('.server-grid-tools, .grid-tools');
    tools.querySelector('.field-hint').textContent = 'Drag headers to reorder; drag edges to resize.';
    let actions = tools.querySelector('.grid-actions');
    if (!actions) {
      actions = document.createElement('span');
      actions.className = 'grid-actions';
      reset.replaceWith(actions);
      actions.appendChild(reset);
    }
    let resetOrder = actions.querySelector('[data-reset-grid-order]');
    if (!resetOrder) {
      resetOrder = document.createElement('button');
      resetOrder.type = 'button';
      resetOrder.className = 'btn';
      resetOrder.textContent = 'Reset order';
      resetOrder.setAttribute('data-reset-grid-order', '');
      actions.appendChild(resetOrder);
    }
    resetOrder.disabled = false;
    let fit = actions.querySelector('[data-fit-grid-columns]');
    if (!fit) {
      fit = document.createElement('button');
      fit.type = 'button';
      fit.className = 'btn';
      fit.textContent = 'Fit columns';
      fit.title = 'Shrink or grow each column to its widest visible cell';
      fit.setAttribute('data-fit-grid-columns', '');
      reset.after(fit);
    }
    fit.disabled = false;
    let fitPage = actions.querySelector('[data-fit-grid-page]');
    if (!fitPage) {
      fitPage = document.createElement('button');
      fitPage.type = 'button';
      fitPage.className = 'btn';
      fitPage.textContent = 'Fit to page';
      fitPage.setAttribute('data-fit-grid-page', '');
      fit.after(fitPage);
    }
    let status = tools.querySelector('[data-grid-status]');
    if (!status) {
      status = document.createElement('span');
      status.className = 'sr-only';
      status.setAttribute('data-grid-status', '');
      status.setAttribute('aria-live', 'polite');
      tools.appendChild(status);
    }

    if (!table.querySelector('colgroup')) {
      const group = document.createElement('colgroup');
      const measured = headers.map(header => Math.min(maxWidth, Math.max(minWidth, Math.round(header.getBoundingClientRect().width))));
      keys.forEach((key, index) => {
        const column = document.createElement('col');
        column.dataset.column = keys.indexOf(key) === index ? key : key + '_' + index;
        column.dataset.label = labels[index];
        column.dataset.defaultWidth = measured[index];
        group.appendChild(column);
      });
      table.prepend(group);
    }
    table.classList.add('resizable-grid');

    const columns = Array.from(table.querySelectorAll('colgroup col'));
    const user = document.body.dataset.gridUser || 'public';
    const page = location.pathname.replace(/\/\d+(?=\/|$)/g, '/:id');
    const heading = table.closest('section, .panel')?.querySelector('h2, h3')?.textContent.replace(/\([^)]*\)/g, '').trim() || '';
    // Optional columns may appear/disappear in a partial update. The grid's
    // identity must not depend on its full current column set.
    const identity = table.dataset.gridKey || heading || keys[0];
    const storageKey = table.dataset.widthsKey || 'idlerthing.grid.widths.' + user + '.' + page + ':' + identity;
    table.dataset.widthsKey = storageKey;
    const orderKey = storageKey + '.order';
    columns.forEach((column, index) => {
      if (!column.hasAttribute('data-default-order')) column.dataset.defaultOrder = index;
    });
    const defaultOrder = [...columns].sort((a, b) => Number(a.dataset.defaultOrder) - Number(b.dataset.defaultOrder))
      .map(column => column.dataset.column).filter(key => key !== 'actions');
    const columnNodes = new Map(columns.map(column => [column.dataset.column, column]));
    for (const row of table.rows) {
      if (row.cells.length === columns.length) {
        Array.from(row.cells).forEach((cell, index) => { cell.dataset.gridColumn = columns[index].dataset.column; });
      }
    }
    let saved = Object.create(null);
    let savedOrder = [];
    const widths = Object.create(null);
    const handles = Object.create(null);
    let drag = null;
    let dropTarget = null;
    let suppressClickUntil = 0;
    let scrollFrame = 0;
    let scrollDirection = 0;
    try {
      const stored = JSON.parse(localStorage.getItem(storageKey) || '{}');
      if (stored && typeof stored === 'object' && !Array.isArray(stored)) {
        for (const [key, width] of Object.entries(stored)) {
          if (/^[a-z0-9_]+$/.test(key) && Number.isInteger(width) && width >= minWidth && width <= maxWidth) {
            saved[key] = width;
          }
        }
      }
    } catch (_) { /* Storage restrictions must not prevent resizing. */ }
    try {
      const stored = JSON.parse(localStorage.getItem(orderKey) || '[]');
      if (Array.isArray(stored) && stored.length <= 128) {
        savedOrder = [...new Set(stored.filter(key => typeof key === 'string' &&
          /^[a-z0-9_]{1,64}$/.test(key) && key !== 'actions'))];
      }
    } catch (_) { /* Ordering also works without persistent browser storage. */ }

    function applyOrder(order) {
      const visible = [...new Set([...order, ...defaultOrder])].filter(key => columnNodes.has(key) && key !== 'actions');
      if (columnNodes.has('actions')) visible.push('actions');
      const focused = table.contains(document.activeElement) ? document.activeElement : null;
      const group = table.querySelector('colgroup');
      for (const key of visible) group.appendChild(columnNodes.get(key));
      for (const row of table.rows) {
        if (row.cells.length !== columns.length) continue;
        const cells = new Map(Array.from(row.cells, cell => [cell.dataset.gridColumn, cell]));
        for (const key of visible) row.appendChild(cells.get(key));
      }
      focused?.focus({preventScroll: true});
    }

    function moveColumn(key, target, after) {
      if (key === target || key === 'actions') return;
      const fullOrder = [...new Set([...savedOrder, ...defaultOrder])].filter(item => item !== key);
      const index = target === 'actions' ? fullOrder.length : fullOrder.indexOf(target) + (after ? 1 : 0);
      if (index < 0) return;
      fullOrder.splice(index, 0, key);
      savedOrder = fullOrder;
      applyOrder(savedOrder);
      try { localStorage.setItem(orderKey, JSON.stringify(savedOrder)); } catch (_) {}
      const position = Array.from(table.querySelectorAll('col')).findIndex(column => column.dataset.column === key) + 1;
      status.textContent = 'Moved ' + columnNodes.get(key).dataset.label + ' column to position ' + position + '.';
    }

    function clearDropTarget() {
      dropTarget?.header.classList.remove('column-drop-before', 'column-drop-after');
      dropTarget = null;
    }

    function stopAutoScroll() {
      cancelAnimationFrame(scrollFrame);
      scrollFrame = 0;
      scrollDirection = 0;
    }

    function autoScroll() {
      scrollFrame = 0;
      if (columnDrag?.table !== table || !scrollDirection) return;
      wrap.scrollLeft += scrollDirection * 14;
      scrollFrame = requestAnimationFrame(autoScroll);
    }

    function endColumnDrag() {
      if (columnDrag?.table !== table) return;
      headers.forEach(header => header.classList.remove('column-dragging'));
      clearDropTarget();
      stopAutoScroll();
      columnDrag = null;
      document.documentElement.classList.remove('reordering-columns');
    }

    function overColumn(event) {
      if (columnDrag?.table !== table) return;
      const header = event.target.closest('th');
      if (!header || header.closest('table') !== table) {
        clearDropTarget();
        return;
      }
      event.preventDefault();
      event.dataTransfer.dropEffect = 'move';
      clearDropTarget();
      const target = header.dataset.gridColumn;
      if (target === columnDrag.key) return;
      const rect = header.getBoundingClientRect();
      const after = target !== 'actions' && event.clientX > rect.left + rect.width / 2;
      header.classList.add(after ? 'column-drop-after' : 'column-drop-before');
      dropTarget = {header, key: target, after};
    }

    function dropColumn(event) {
      if (columnDrag?.table !== table) return;
      event.preventDefault();
      if (dropTarget) moveColumn(columnDrag.key, dropTarget.key, dropTarget.after);
      suppressClickUntil = Date.now() + 250;
      endColumnDrag();
    }

    function dragOverGrid(event) {
      if (columnDrag?.table !== table) return;
      const rect = wrap.getBoundingClientRect();
      scrollDirection = event.clientX < rect.left + 32 ? -1 : event.clientX > rect.right - 32 ? 1 : 0;
      if (scrollDirection && !scrollFrame) scrollFrame = requestAnimationFrame(autoScroll);
      if (!scrollDirection) stopAutoScroll();
    }

    function leaveGrid(event) {
      if (!wrap.contains(event.relatedTarget)) {
        stopAutoScroll();
        clearDropTarget();
      }
    }

    function suppressDragClick(event) {
      if (Date.now() < suppressClickUntil) {
        event.preventDefault();
        event.stopImmediatePropagation();
      }
    }

    function applyWidths() {
      let total = 0;
      for (const column of columns) {
        const key = column.dataset.column;
        const width = widths[key];
        column.style.width = width + 'px';
        total += width;
        if (handles[key]) handles[key].setAttribute('aria-valuenow', width);
      }
      table.style.width = total + 'px';
    }

    function setWidth(key, width) {
      widths[key] = Math.min(maxWidth, Math.max(minWidth, Math.round(width)));
      applyWidths();
    }

    function saveWidth(key) {
      saved[key] = widths[key];
      try { localStorage.setItem(storageKey, JSON.stringify(saved)); } catch (_) {}
    }

    function endDrag(event) {
      if (!drag || (event && event.pointerId !== drag.pointerId)) return;
      saveWidth(drag.key);
      handles[drag.key].classList.remove('resizing');
      document.documentElement.classList.remove('resizing-columns');
      drag = null;
    }

    function moveDrag(event) {
      if (!drag || event.pointerId !== drag.pointerId) return;
      setWidth(drag.key, drag.width + event.clientX - drag.x);
    }

    columns.forEach((column, index) => {
      const key = column.dataset.column;
      const defaultWidth = Number(column.dataset.defaultWidth);
      widths[key] = saved[key] || defaultWidth;
      if (key === 'actions') return;
      const header = table.tHead.rows[0].cells[index];
      header.querySelector('.column-reorder-handle')?.remove();
      header.draggable = true;
      header.querySelectorAll('a').forEach(link => { link.draggable = false; });
      const reorder = document.createElement('button');
      reorder.type = 'button';
      reorder.className = 'column-reorder-handle';
      reorder.draggable = true;
      reorder.textContent = '⠿';
      reorder.setAttribute('aria-label', 'Move ' + column.dataset.label + ' column');
      reorder.title = 'Drag to move; Left/Right keys move the column; Home/End move to the first/last position';
      reorder.addEventListener('click', event => event.stopPropagation());
      reorder.addEventListener('keydown', event => {
        if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key)) return;
        event.preventDefault();
        const visible = Array.from(table.querySelectorAll('col'), column => column.dataset.column).filter(key => key !== 'actions');
        const index = visible.indexOf(key);
        if (event.key === 'Home') moveColumn(key, visible[0], false);
        else if (event.key === 'End') moveColumn(key, visible[visible.length - 1], true);
        else if (event.key === 'ArrowLeft' && index > 0) moveColumn(key, visible[index - 1], false);
        else if (event.key === 'ArrowRight' && index < visible.length - 1) moveColumn(key, visible[index + 1], true);
      });
      header.prepend(reorder);
      header.addEventListener('dragstart', event => {
        if (drag || event.target.closest('.column-resizer')) {
          event.preventDefault();
          return;
        }
        columnDrag = {table, key};
        event.dataTransfer.effectAllowed = 'move';
        event.dataTransfer.setData('text/plain', column.dataset.label);
        header.classList.add('column-dragging');
        document.documentElement.classList.add('reordering-columns');
      });
      header.querySelector('.column-resizer')?.remove();
      const handle = document.createElement('span');
      handle.className = 'column-resizer';
      handle.tabIndex = 0;
      handle.setAttribute('role', 'separator');
      handle.setAttribute('aria-orientation', 'vertical');
      handle.setAttribute('aria-label', 'Resize ' + column.dataset.label + ' column');
      handle.setAttribute('aria-valuemin', minWidth);
      handle.setAttribute('aria-valuemax', maxWidth);
      handle.title = 'Drag to resize; double-click to reset';
      handle.addEventListener('pointerdown', event => {
        if (event.button !== 0) return;
        event.preventDefault();
        event.stopPropagation();
        handle.focus({preventScroll: true});
        handle.setPointerCapture(event.pointerId);
        drag = {key, x: event.clientX, width: widths[key], pointerId: event.pointerId};
        handle.classList.add('resizing');
        document.documentElement.classList.add('resizing-columns');
      });
      handle.addEventListener('click', event => event.stopPropagation());
      handle.addEventListener('dragstart', event => { event.preventDefault(); event.stopPropagation(); });
      handle.addEventListener('dblclick', event => {
        event.preventDefault();
        setWidth(key, defaultWidth);
        saveWidth(key);
      });
      handle.addEventListener('keydown', event => {
        if (!['ArrowLeft', 'ArrowRight', 'Home'].includes(event.key)) return;
        event.preventDefault();
        const step = event.shiftKey ? 50 : 10;
        setWidth(key, event.key === 'Home' ? defaultWidth : widths[key] + (event.key === 'ArrowRight' ? step : -step));
        saveWidth(key);
      });
      header.appendChild(handle);
      handles[key] = handle;
    });

    function resetWidths() {
      endDrag();
      saved = Object.create(null);
      try { localStorage.removeItem(storageKey); } catch (_) {}
      for (const column of columns) widths[column.dataset.column] = Number(column.dataset.defaultWidth);
      applyWidths();
    }

    // The width each column needs for its widest visible cell. Auto table
    // layout does the measuring: with the fixed widths lifted and the table at
    // max-content width (so the scroll wrapper cannot squeeze it), the browser
    // lays each column out at max-content (wrapping cells stop at their
    // max-width), and the header rect is then exactly the width the column
    // needs. Everything is restored before returning, within one task, so
    // nothing is painted in between. The actions column is measured too, so
    // a fit leaves no spare room after its buttons.
    function measureContentWidths() {
      table.classList.add('measuring-columns');
      for (const column of columns) column.style.width = 'auto';
      table.style.width = '';
      const measured = Object.create(null);
      for (const header of table.tHead.rows[0].cells) {
        const key = header.dataset.gridColumn;
        measured[key] = Math.min(maxWidth, Math.max(minWidth, Math.ceil(header.getBoundingClientRect().width)));
      }
      table.classList.remove('measuring-columns');
      applyWidths();
      return measured;
    }

    function totalOf(measured) {
      return columns.reduce((total, column) => total + measured[column.dataset.column], 0);
    }

    function saveAllWidths() {
      for (const column of columns) saved[column.dataset.column] = widths[column.dataset.column];
      try { localStorage.setItem(storageKey, JSON.stringify(saved)); } catch (_) {}
    }

    // Fit to page only makes sense when the fitted content leaves room to
    // grow into; otherwise the grid would still scroll and the button lies.
    // Re-evaluated whenever the wrapper's size changes.
    function updateFitPage(measured) {
      const fits = totalOf(measured || measureContentWidths()) < wrap.clientWidth;
      fitPage.disabled = !fits;
      fitPage.title = fits
        ? 'Fit columns to their contents, then widen them to fill the page'
        : 'The columns are already wider than the page';
    }

    function fitWidths() {
      endDrag();
      const measured = measureContentWidths();
      for (const column of columns) widths[column.dataset.column] = measured[column.dataset.column];
      applyWidths();
      saveAllWidths();
      updateFitPage(measured);
      status.textContent = 'Fitted columns to their contents.';
    }

    // Fit columns, then share the slack up to the wrapper's width among the
    // data columns in proportion to their content, so the grid ends flush
    // with the page and nothing scrolls horizontally. A column that hits
    // maxWidth drops out and its unused share goes round again, so the grid
    // still fills the page whenever the combined limits allow. The actions
    // column stays at its content width so the last data column ends at
    // the buttons, not at a strip of empty cell.
    function fitToPage() {
      endDrag();
      const measured = measureContentWidths();
      // Collapsed borders render the table a pixel or so wider than the sum
      // of its columns; that chrome is part of what has to fit.
      const chrome = Math.max(0, Math.ceil(table.getBoundingClientRect().width - totalOf(widths)));
      let slack = wrap.clientWidth - chrome - totalOf(measured);
      if (slack <= 0) {
        updateFitPage(measured);
        return;
      }
      for (const column of columns) widths[column.dataset.column] = measured[column.dataset.column];
      const dataKeys = columns.map(column => column.dataset.column).filter(key => key !== 'actions');
      let open = dataKeys.filter(key => widths[key] < maxWidth);
      while (slack > 0 && open.length) {
        const base = open.reduce((total, key) => total + widths[key], 0);
        let given = 0;
        open.forEach((key, index) => {
          const share = index === open.length - 1 ? slack - given : Math.floor(slack * widths[key] / base);
          const grown = Math.min(maxWidth, widths[key] + share);
          given += grown - widths[key];
          widths[key] = grown;
        });
        slack -= given;
        open = open.filter(key => widths[key] < maxWidth);
      }
      applyWidths();
      // Safety net for any rounding the chrome estimate missed: trim a sliver
      // of scroll off the widest column rather than leave it.
      const over = wrap.scrollWidth - wrap.clientWidth;
      if (over > 0) {
        const widest = dataKeys.reduce((best, key) => widths[key] > widths[best] ? key : best, dataKeys[0]);
        widths[widest] = Math.max(minWidth, widths[widest] - over);
        applyWidths();
      }
      saveAllWidths();
      updateFitPage(measured);
      status.textContent = 'Fitted columns to the page.';
    }

    function resetColumnOrder() {
      endColumnDrag();
      savedOrder = [];
      try { localStorage.removeItem(orderKey); } catch (_) {}
      applyOrder(defaultOrder);
      status.textContent = 'Restored the default column order.';
    }

    applyWidths();
    applyOrder(savedOrder);
    // The actions column has no handle, so a saved width that no longer
    // fits its controls (saved under Compact tables, restored without) would
    // clip them for good. Floor it at the current content width.
    const initial = measureContentWidths();
    if (widths.actions < initial.actions) {
      widths.actions = initial.actions;
      applyWidths();
    }
    updateFitPage(initial);
    // Coalesce size changes to one measurement per frame: a window drag fires
    // continuously and each measurement forces a layout of the whole table.
    let pageFrame = 0;
    const pageWatch = typeof ResizeObserver === 'function' ? new ResizeObserver(() => {
      if (!pageFrame) pageFrame = requestAnimationFrame(() => { pageFrame = 0; updateFitPage(); });
    }) : null;
    pageWatch?.observe(wrap);
    reset.addEventListener('click', resetWidths);
    fit.addEventListener('click', fitWidths);
    fitPage.addEventListener('click', fitToPage);
    resetOrder.addEventListener('click', resetColumnOrder);
    table.addEventListener('dragover', overColumn);
    table.addEventListener('drop', dropColumn);
    table.addEventListener('dragend', endColumnDrag);
    table.addEventListener('click', suppressDragClick, true);
    wrap.addEventListener('dragover', dragOverGrid);
    wrap.addEventListener('dragleave', leaveGrid);
    document.addEventListener('pointermove', moveDrag);
    document.addEventListener('pointerup', endDrag);
    document.addEventListener('pointercancel', endDrag);

    grids.set(table, { head: table.tHead, cleanup: () => {
      endDrag();
      endColumnDrag();
      pageWatch?.disconnect();
      cancelAnimationFrame(pageFrame);
      reset.removeEventListener('click', resetWidths);
      fit.removeEventListener('click', fitWidths);
      fitPage.removeEventListener('click', fitToPage);
      resetOrder.removeEventListener('click', resetColumnOrder);
      table.removeEventListener('dragover', overColumn);
      table.removeEventListener('drop', dropColumn);
      table.removeEventListener('dragend', endColumnDrag);
      table.removeEventListener('click', suppressDragClick, true);
      wrap.removeEventListener('dragover', dragOverGrid);
      wrap.removeEventListener('dragleave', leaveGrid);
      document.removeEventListener('pointermove', moveDrag);
      document.removeEventListener('pointerup', endDrag);
      document.removeEventListener('pointercancel', endDrag);
    }});
  }

  function initGrids() {
    for (const [table, grid] of grids) {
      if (!table.isConnected || table.tHead !== grid.head) {
        grid.cleanup();
        grids.delete(table);
      }
    }
    const serverReset = document.getElementById('reset-server-widths');
    if (serverReset) {
      const empty = !document.querySelector('#server-table-wrap table');
      serverReset.disabled = empty;
      const tools = serverReset.closest('.server-grid-tools');
      tools.querySelectorAll('[data-reset-grid-order], [data-fit-grid-columns]')
        .forEach(button => { button.disabled = empty; });
      const fitPage = tools.querySelector('[data-fit-grid-page]');
      if (fitPage && empty) fitPage.disabled = true;
    }
    document.querySelectorAll('table.tbl').forEach(table => {
      if (!grids.has(table)) initGrid(table);
    });
  }

  document.addEventListener('DOMContentLoaded', initGrids);
  document.addEventListener('htmx:afterSwap', initGrids);
  document.addEventListener('htmx:historyRestore', initGrids);
})();
