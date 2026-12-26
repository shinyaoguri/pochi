// ホストのテスト用の、最小限の偽の document。
export class FakeElement {
  constructor(tag) {
    this.tagName = tag;
    this.children = [];
    this.parent = null;
    this.style = {};
    this.dataset = {};
    this.className = "";
    this.listeners = {};
  }
  addEventListener(type, fn) {
    this.listeners[type] = fn;
  }
  getBoundingClientRect() {
    return { left: 0, top: 0, width: 0, height: 0 };
  }
  appendChild(c) {
    c.parent = this;
    this.children.push(c);
    return c;
  }
  remove() {
    if (this.parent) this.parent.children = this.parent.children.filter((c) => c !== this);
    this.parent = null;
  }
  replaceChildren(...cs) {
    for (const c of this.children) c.parent = null;
    this.children = [];
    for (const c of cs) this.appendChild(c);
  }
}
export const fakeDoc = { createElement: (tag) => new FakeElement(tag) };
export const silentLog = { info() {}, warn() {}, error() {} };
