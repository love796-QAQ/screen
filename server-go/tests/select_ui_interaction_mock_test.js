const assert = require('assert');
const fs = require('fs');
const vm = require('vm');

class Node {
  constructor(tag = 'div') { this.tagName = tag.toUpperCase(); this.children = []; this.parentNode = null; this.attributes = new Map(); this.dataset = {}; this.style = {}; this.className = ''; this.classList = { add: () => {}, remove: () => {} }; this.listeners = {}; this.hidden = false; this.disabled = false; this.textContent = ''; this.scrollLeft = 0; this.scrollTop = 0; this.clientLeft = 0; this.clientTop = 0; this.offsetWidth = 240; this.offsetHeight = 80; this._rect = { left: 20, top: 40, width: 240, height: 40 }; }
  append(...nodes) { for (const node of nodes) { node.parentNode?.removeChild(node); node.parentNode = this; this.children.push(node); } }
  after(node) { const parent = this.parentNode; const index = parent.children.indexOf(this); node.parentNode?.removeChild(node); node.parentNode = parent; parent.children.splice(index + 1, 0, node); }
  removeChild(node) { const index = this.children.indexOf(node); if (index >= 0) this.children.splice(index, 1); node.parentNode = null; }
  remove() { this.parentNode?.removeChild(this); }
  replaceChildren(...nodes) { for (const node of this.children) node.parentNode = null; this.children = []; this.append(...nodes); }
  setAttribute(name, value) { this.attributes.set(name, String(value)); }
  getAttribute(name) { return this.attributes.has(name) ? this.attributes.get(name) : null; }
  hasAttribute(name) { return this.attributes.has(name); }
  removeAttribute(name) { this.attributes.delete(name); }
  addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn); }
  removeEventListener(type, fn) { this.listeners[type] = (this.listeners[type] || []).filter(x => x !== fn); }
  dispatchEvent(event) { for (const fn of this.listeners[event.type] || []) fn(event); return true; }
  matches(selector) { return selector === ':popover-open' ? !!this._popoverOpen : false; }
  showPopover() { if (!this.hasAttribute('popover')) throw new Error('popover API called without popover'); this._popoverOpen = true; }
  hidePopover() { this._popoverOpen = false; }
  querySelectorAll(selector) { const found = []; const walk = node => { for (const child of node.children) { if (selector === 'button' && child.tagName === 'BUTTON') found.push(child); walk(child); } }; walk(this); return found; }
  querySelector(selector) { const match = /^\[data-option-index="(\d+)"\]$/.exec(selector); return match ? this.querySelectorAll('button').find(node => node.dataset.optionIndex === match[1]) : this.querySelectorAll('button')[0] || null; }
  contains(node) { return node === this || this.children.some(child => child.contains(node)); }
  closest(selector) { let node = this; while (node) { if (selector === 'dialog' && node.tagName === 'DIALOG') return node; if (selector === '.modal-body' && String(node.className).split(/\s+/).includes('modal-body')) return node; node = node.parentNode; } return null; }
  getBoundingClientRect() { const rect = this._rect; return { ...rect, right: rect.right ?? rect.left + rect.width, bottom: rect.bottom ?? rect.top + rect.height, height: rect.height ?? rect.bottom - rect.top }; }
  get offsetParent() { return this.style.position === 'absolute' ? (this._offsetParent || (this.parentNode?.tagName === 'BODY' ? null : this.parentNode)) : null; }
  focus() { this.focused = true; }
  get scrollHeight() { return Math.max(80, this.children.length * 40); }
}

class Select extends Node {
  constructor(options) { super('select'); this.options = options; this.dataset = {}; this.required = false; this.tabIndex = 0; this.selectedIndex = options.findIndex(option => option.selected); }
  get value() { return this.options[this.selectedIndex]?.value || ''; }
  set value(value) { const index = this.options.findIndex(option => option.value === value); if (index >= 0) this.selectedIndex = index; }
  set selectedIndex(index) { this._selectedIndex = index; this.options?.forEach((option, optionIndex) => { option.selected = optionIndex === index; }); }
  get selectedIndex() { return this._selectedIndex; }
}

function option(value, text, selected = false, disabled = false, placeholder = false) { return { value, text, selected, disabled, dataset: placeholder ? { placeholder: 'true' } : {}, parentElement: null }; }
function runtime() {
  const document = new Node('#document'); document.body = new Node('body'); document.append(document.body); document.createElement = tag => tag === 'canvas' ? { getContext: () => ({ font: '', measureText: text => ({ width: String(text).length * 8 }) }) } : new Node(tag); document.querySelectorAll = () => []; document.fonts = { ready: Promise.resolve() };
  const window = { addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn); }, removeEventListener() {}, listeners: {} };
  const context = { window, document, MutationObserver: class { observe() {} disconnect() {} }, Event: class { constructor(type, init = {}) { this.type = type; Object.assign(this, init); } }, getComputedStyle: () => ({ font: '14px sans-serif' }), innerWidth: 900, innerHeight: 700, Math, Date, Map, WeakMap, Object, String, Array, console, Promise, setTimeout, clearTimeout };
  vm.runInNewContext(fs.readFileSync('server-go/web/select-ui.js', 'utf8'), context);
  return { document, window, Select };
}

const { document, window, Select: MockSelect } = runtime();
const dialog = new Node('dialog'); dialog.open = true; dialog.clientLeft = 2; dialog.clientTop = 3; dialog.offsetWidth = 500; dialog.offsetHeight = 500; dialog._rect = { left: 100, top: 100, width: 500, height: 500 }; document.body.append(dialog);
const modalBody = new Node('div'); modalBody.className = 'modal-body'; modalBody._rect = { left: 130, top: 180, width: 440, height: 370 }; dialog.append(modalBody);
const protocol = new MockSelect([option('http', 'HTTP', true), option('https', 'HTTPS')]); modalBody.append(protocol);
let port = 80; protocol.addEventListener('change', () => { port = protocol.value === 'https' ? 443 : 80; });
const protocolUI = window.SelectUI.make(protocol);
protocolUI.box._rect = { left: 170, top: 477, width: 240, height: 40 };
protocolUI.show();
assert.strictEqual(protocolUI.list.parentNode, dialog, 'dialog list stays in modal subtree');
assert.strictEqual(protocolUI.list.hasAttribute('popover'), false, 'dialog list is not UA popover-hidden');
assert.strictEqual(protocolUI.list.hidden, false, 'dialog list is visible after click');
const renderedTop = () => dialog.getBoundingClientRect().top + (dialog.clientTop + Number.parseFloat(protocolUI.list.style.top) - dialog.scrollTop) * (dialog.getBoundingClientRect().height / dialog.offsetHeight);
assert.strictEqual(renderedTop(), 521, 'dialog list uses the available viewport below its trigger instead of covering the field above');
protocolUI.list.querySelectorAll('button')[1].onclick();
assert.strictEqual(protocol.value, 'https'); assert.strictEqual(port, 443, 'HTTPS selection updates the port');
protocolUI.show(); protocolUI.list.querySelectorAll('button')[0].onclick();
assert.strictEqual(protocol.value, 'http'); assert.strictEqual(port, 80, 'HTTP selection restores the port');
protocolUI.show(); protocolUI.box._rect = { left: 170, top: 300, width: 240, height: 40 }; for (const listener of window.listeners.scroll || []) listener({ type: 'scroll' }); assert.strictEqual(renderedTop(), 344, 'modal-body scroll repositions to trigger bottom plus gap in viewport coordinates');

const identity = new MockSelect([option('', '暂无已保存身份', true, true)]); modalBody.append(identity); const identityUI = window.SelectUI.make(identity); identityUI.show();
assert.strictEqual(identityUI.list.hidden, false, 'disabled identity list still opens'); assert.strictEqual(identityUI.list.querySelectorAll('button')[0].disabled, true, 'disabled identity cannot be selected'); identityUI.list.querySelectorAll('button')[0].onclick(); assert.strictEqual(identity.selectedIndex, 0, 'disabled identity does not change selection');

const placeholderIdentity = new MockSelect([option('', '请选择 SSH 身份', true, true, true)]); placeholderIdentity.dataset.emptyState = '暂无已保存身份'; modalBody.append(placeholderIdentity); const placeholderUI = window.SelectUI.make(placeholderIdentity); placeholderUI.show();
assert.strictEqual(placeholderUI.list.querySelectorAll('button').length, 1, 'placeholder is not a menu choice'); assert.strictEqual(placeholderUI.list.querySelectorAll('button')[0].textContent, '暂无已保存身份', 'empty state has an explicit disabled row'); assert.strictEqual(placeholderUI.list.querySelectorAll('button')[0].disabled, true, 'empty state cannot be selected');

const normal = new MockSelect([option('a', 'A', true), option('b', 'B')]); document.body.append(normal); const normalUI = window.SelectUI.make(normal); normalUI.show(); assert.strictEqual(normalUI.list.hasAttribute('popover'), true, 'normal page select keeps popover behavior'); assert.strictEqual(normalUI.list._popoverOpen, true, 'normal page popover opens');
console.log('select UI modal/native interaction mock: PASS');
