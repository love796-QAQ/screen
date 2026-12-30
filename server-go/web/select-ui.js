(() => {
  "use strict";
  const instances = new WeakMap();
  const selector = "select:not([data-select-ui=off])";
  let measureCanvas;
  let activeInstance;
  function textWidth(text, font) { const canvas = measureCanvas || (measureCanvas = document.createElement("canvas")); const context = canvas.getContext("2d"); context.font = font; return context.measureText(text).width; }
  // Keep the content-sized trigger large enough for the widest choice. This
  // includes the field label, selected marker, arrow, gaps and padding.
  function contentWidth(widest, available, label = 0) { return Math.ceil(Math.min(available, Math.max(96, Math.max(widest, label) + 70))); }
  function geometry(rect, desiredWidth, desiredHeight, viewportWidth = innerWidth, viewportHeight = innerHeight) { const edge = 8, width = Math.min(Math.max(rect.width, desiredWidth), viewportWidth - edge * 2), below = viewportHeight - rect.bottom, upwards = below < desiredHeight && rect.top > below, height = Math.min(desiredHeight, Math.max(80, (upwards ? rect.top : below) - edge)); return { left: Math.max(edge, Math.min(rect.left, viewportWidth - width - edge)), width, height, top: upwards ? Math.max(edge, rect.top - height - 4) : Math.min(rect.bottom + 4, viewportHeight - height - edge), upwards }; }
  function scaleFor(parent, rect) { return { x: parent?.offsetWidth ? rect.width / parent.offsetWidth : 1, y: parent?.offsetHeight ? rect.height / parent.offsetHeight : 1 }; }
  // Convert a viewport point to the CSS coordinate system that the browser
  // actually picked for an absolutely positioned portal.  In particular, a
  // modal in the top layer can have a transformed containing block which is
  // neither the dialog nor the scrolling modal body.
  function localPoint(parent, point) {
    const rect = parent.getBoundingClientRect(), scale = scaleFor(parent, rect);
    return {
      left: parent.scrollLeft + (point.left - rect.left) / scale.x - (parent.clientLeft || 0),
      top: parent.scrollTop + (point.top - rect.top) / scale.y - (parent.clientTop || 0),
      scale
    };
  }

  function make(select) {
    if (instances.has(select)) return instances.get(select);
    const box = document.createElement("button"), list = document.createElement("div");
    const id = "select-ui-" + Math.random().toString(36).slice(2);
    const oldTabIndex = select.getAttribute("tabindex"), ownerDialog = select.closest?.("dialog");
    let open = false, active = 0, typed = "", typedAt = 0;
    box.type = "button"; box.className = "select-ui"; if (select.dataset.size) box.dataset.selectSize = select.dataset.size;
    box.setAttribute("role", "combobox"); box.setAttribute("aria-controls", id); box.setAttribute("aria-expanded", "false");
    list.className = "select-ui-list"; list.id = id; list.setAttribute("role", "listbox");
    // A dialog descendant is rendered with local absolute positioning. Giving
    // it popover=manual would keep it UA-hidden until showPopover(), which we
    // intentionally do not call inside a modal (the external top layer is inert).
    if (!ownerDialog) list.setAttribute("popover", "manual");
    list.hidden = true;
    select.classList.add("select-ui-native"); select.tabIndex = -1; select.after(box); document.body.append(list);
    const options = () => [...select.options];
    // Placeholders are explicit metadata, never inferred from their wording or
    // value. An empty value can be a real domain value (for example, no parent
    // department), so it remains selectable unless marked here.
    const placeholder = option => option.dataset?.placeholder === "true";
    const unavailable = option => option.disabled || option.parentElement?.disabled || placeholder(option);
    const menuChoices = () => options().map((option, index) => ({ option, index })).filter(({ option }) => !placeholder(option));
    const contentSized = select.dataset.size === "content";
    function fitContentWidth() {
      if (!contentSized) { box.style.width = ""; return; }
      const font = getComputedStyle(box).font, filters = select.closest?.(".ops-filters"), container = filters || select.parentElement, containerRect = container?.getBoundingClientRect(), available = Math.max(80, Math.min(innerWidth - 16, containerRect?.right - box.getBoundingClientRect().left || innerWidth - 16));
      const widest = Math.max(0, ...options().map(option => textWidth(option.text || "", font)));
      const label = textWidth((select.parentElement?.childNodes?.[0]?.textContent || "").trim(), font);
      box.style.width = contentWidth(widest, available, label) + "px";
      box.style.maxWidth = "100%";
    }
    const restoredDescriptors = new Map();
    function observeAssignment(name) {
      const own = Object.getOwnPropertyDescriptor(select, name);
      let proto = select, descriptor;
      while (!descriptor && (proto = Object.getPrototypeOf(proto))) descriptor = Object.getOwnPropertyDescriptor(proto, name);
      if (!descriptor?.get || !descriptor?.set) return;
      restoredDescriptors.set(name, own);
      try { Object.defineProperty(select, name, { configurable: true, enumerable: descriptor.enumerable, get: () => descriptor.get.call(select), set: value => { descriptor.set.call(select, value); render(); } }); } catch (_) { restoredDescriptors.delete(name); }
    }

    function render() {
      const choices = options(), selected = choices.findIndex(option => option.selected);
      active = selected < 0 ? 0 : selected;
      box.textContent = selected < 0 ? "" : choices[active]?.text || "";
      // Keep an empty/disabled list openable so the operator can see its
      // explicit unavailable state; choose() and keyboard navigation still
      // refuse disabled choices.
      box.disabled = select.disabled;
      box.setAttribute("aria-required", String(select.required));
      const visible = menuChoices();
      const items = visible.length ? visible.map(({ option, index }) => {
        const item = document.createElement("button");
        item.type = "button"; item.className = "select-ui-option";
        item.setAttribute("role", "option"); item.setAttribute("aria-selected", String(option.selected));
        item.disabled = unavailable(option); item.setAttribute("aria-disabled", String(item.disabled)); item.textContent = option.text;
        item.dataset.optionIndex = String(index); item.onclick = () => choose(index);
        return item;
      }) : [Object.assign(document.createElement("button"), { type: "button", className: "select-ui-option select-ui-empty", disabled: true, textContent: select.dataset.emptyState || "暂无可选项" })];
      if (!visible.length) { items[0].setAttribute("role", "option"); items[0].setAttribute("aria-disabled", "true"); }
      list.replaceChildren(...items);
      fitContentWidth();
    }
    function place() {
      // A previous opening may have capped this list. Remove that cap before
      // measuring so a three-row menu gets its natural height instead of a
      // stale max-height and a one-pixel overflow scrollbar.
      const rect = box.getBoundingClientRect(), insideDialog = ownerDialog?.open && list.parentNode === ownerDialog;
      // Width affects wrapping and therefore natural height. Establish the
      // final control width before reading scrollHeight; dialogs may be scaled.
      if (!insideDialog) list.style.width = rect.width + "px";
      else {
        list.style.position = "absolute";
        const parent = list.offsetParent;
        list.style.width = parent ? rect.width / localPoint(parent, rect).scale.x + "px" : rect.width + "px";
      }
      list.style.maxHeight = "none";
      const listStyle = getComputedStyle(list), border = (parseFloat(listStyle.borderTopWidth) || 0) + (parseFloat(listStyle.borderBottomWidth) || 0), naturalHeight = Math.ceil((list.scrollHeight || 0) + border), desiredHeight = Math.min(innerWidth <= 980 ? 276 : 220, Math.max(80, naturalHeight));
      if (!insideDialog) {
        // The menu is exactly the trigger's border-box width. Long choices
        // wrap inside it rather than making only the menu wider.
        const point = geometry(rect, rect.width, desiredHeight);
        Object.assign(list.style, { position: "fixed", left: point.left + "px", width: point.width + "px", maxHeight: point.height + "px", top: point.top + "px" });
        return;
      }
      // The dialog may be in the top layer, zoomed, or have a UA-defined
      // containing block. Derive CSS coordinates from the actual offsetParent
      // instead of assuming the dialog's border box is that origin.
      // Lists may extend over the modal footer, so choose their direction from
      // the real viewport rather than the scroll body's small remaining area.
      // This prevents a short edit dialog from needlessly covering the field
      // immediately above the trigger.
      const viewport = { left: 0, top: 0, width: innerWidth, height: innerHeight };
      const localRect = { left: rect.left - viewport.left, top: rect.top - viewport.top, bottom: rect.bottom - viewport.top, width: rect.width };
      const point = geometry(localRect, localRect.width, desiredHeight, viewport.width, viewport.height);
      const target = { left: viewport.left + point.left, top: viewport.top + point.top };
      list.style.position = "absolute";
      const parent = list.offsetParent;
      if (!parent) {
        Object.assign(list.style, { position: "fixed", left: target.left + "px", width: point.width + "px", maxHeight: point.height + "px", top: target.top + "px" });
        return;
      }
      const local = localPoint(parent, target);
      Object.assign(list.style, {
        position: "absolute",
        left: local.left + "px",
        top: local.top + "px",
        width: point.width / local.scale.x + "px", maxHeight: point.height / local.scale.y + "px"
      });
    }
    function close() { open = false; if (list.matches?.(":popover-open")) list.hidePopover?.(); list.hidden = true; if (activeInstance === api) activeInstance = undefined; box.setAttribute("aria-expanded", "false"); }
    function show() {
      if (box.disabled) return;
      activeInstance?.close();
      // A modal dialog makes external body children inert. Keep its list inside
      // the dialog and convert viewport coordinates to that local origin.
      // Outside dialogs the Popover API remains useful for normal page selects.
      const listHost = ownerDialog?.open ? ownerDialog : document.body;
      if (list.parentNode !== listHost) listHost.append(list);
      if (listHost === ownerDialog) list.removeAttribute("popover");
      else if (!list.hasAttribute("popover")) list.setAttribute("popover", "manual");
      // A dialog is a flex container. Set its portal out of normal flow before
      // revealing it, otherwise the list briefly changes dialog height and the
      // browser recenters the modal between measuring the trigger and placing
      // the list.
      if (listHost === ownerDialog) list.style.position = "absolute";
      open = true; activeInstance = api; render(); list.hidden = false;
      if (!ownerDialog?.open && list.showPopover && !list.matches(":popover-open")) list.showPopover();
      place(); box.setAttribute("aria-expanded", "true");
      const selected = list.querySelector(`[data-option-index="${active}"]`);
      const target = selected && !selected.disabled ? selected : list.querySelector("button:not(:disabled)");
      if (target) {
        active = Number(target.dataset.optionIndex);
        target.focus({preventScroll:true});
        list.scrollTop = Math.max(0, target.offsetTop - (list.clientHeight - target.offsetHeight) / 2);
      }
    }
    function choose(index) {
      if (!options()[index] || unavailable(options()[index])) return;
      select.selectedIndex = index;
      select.dispatchEvent(new Event("input", { bubbles: true })); select.dispatchEvent(new Event("change", { bubbles: true }));
      render(); close(); box.focus();
    }
    function typeahead(key) {
      const now = Date.now(); typed = now - typedAt > 700 ? key : typed + key; typedAt = now;
      const found = options().findIndex(option => !unavailable(option) && option.text.trim().toLowerCase().startsWith(typed.toLowerCase()));
      if (found >= 0) { active = found; list.querySelector(`[data-option-index="${active}"]`)?.focus(); }
    }
    function keydown(event) {
      const choices = options();
      if (event.key === "ArrowDown" || event.key === "ArrowUp") {
        event.preventDefault(); if (!open) show();
        if (!menuChoices().length) return;
        let next = active;
        do { next = (next + (event.key === "ArrowDown" ? 1 : -1) + choices.length) % choices.length; } while (unavailable(choices[next]) && next !== active);
        active = next;
        list.querySelector(`[data-option-index="${active}"]`)?.focus();
      } else if (event.key === "Enter" || event.key === " ") { event.preventDefault(); open ? choose(active) : show(); }
      else if (event.key === "Escape") close();
      else if (event.key.length === 1 && !event.ctrlKey && !event.metaKey && !event.altKey) typeahead(event.key);
    }
    box.onclick = () => open ? close() : show();
    box.onkeydown = keydown;
    list.onkeydown = event => { if (event.key === "Tab") { close(); box.focus(); } else { keydown(event); if (event.key === "Escape") box.focus(); } };
    select.addEventListener("input", render); select.addEventListener("change", render);
    observeAssignment("value"); observeAssignment("selectedIndex");
    const mutation = new MutationObserver(render);
    mutation.observe(select, { childList: true, subtree: true, attributes: true, attributeFilter: ["disabled", "selected", "label"] });
    select.addEventListener("invalid", event => { event.preventDefault(); box.focus(); show(); });
    const outside = event => { if (open && !box.contains(event.target) && !list.contains(event.target)) close(); };
    const reposition = event => {
      if (event?.target === list) return;
      fitContentWidth();
      if (open) place();
    };
    document.addEventListener("pointerdown", outside);
    window.addEventListener("resize", reposition); window.addEventListener("scroll", reposition, true);
    ownerDialog?.addEventListener("close", close);
    render();
    document.fonts?.ready?.then(reposition);
    const labels = document.querySelectorAll ? document.querySelectorAll("label[for]") : [];
    const labelNode = [...labels].find(label => label.getAttribute("for") === select.id);
    const labelled = select.getAttribute("aria-label") || labelNode?.textContent || select.closest?.("label")?.firstChild?.textContent;
    if (labelled) box.setAttribute("aria-label", labelled.trim());
    const labelClick = event => { event.preventDefault(); box.focus(); show(); };
    labelNode?.addEventListener("click", labelClick);
    const api = { box, list, render, show, close, refreshLayout: reposition, destroy() { close(); mutation.disconnect(); document.removeEventListener("pointerdown", outside); window.removeEventListener("resize", reposition); window.removeEventListener("scroll", reposition, true); ownerDialog?.removeEventListener("close", close); labelNode?.removeEventListener("click", labelClick); for (const [name, old] of restoredDescriptors) old ? Object.defineProperty(select, name, old) : delete select[name]; if (oldTabIndex === null) select.removeAttribute("tabindex"); else select.setAttribute("tabindex", oldTabIndex); list.remove(); box.remove(); select.classList.remove("select-ui-native"); instances.delete(select); } };
    instances.set(select, api); return api;
  }
  window.SelectUI = {
    enhance(root = document, selectSelector = selector) { return [...root.querySelectorAll(selectSelector)].map(make); },
    make,
    refresh(select) { const api = instances.get(select) || make(select); api.render(); return api; },
    destroy(select) { instances.get(select)?.destroy(); },
    geometry,
    contentWidth
  };
})();
