"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const designer = fs.readFileSync(path.join(__dirname, "assets/portal_designer.js"), "utf8");

function visualRoundTrip(source) {
  const template = { value: source };
  const styles = { value: "body { color: teal; }" };
  const toggle = { addEventListener: (_, listener) => { toggle.click = listener; } };
  const canvas = { setAttribute() {} };
  const fields = {
    "textarea[data-designer-template]": template,
    "textarea[data-designer-styles]": styles,
    ".designer-canvas": canvas,
    ".designer-toggle": toggle
  };
  const classes = new Set();
  const root = {
    classList: {
      contains: name => classes.has(name),
      add: name => classes.add(name),
      remove: name => classes.delete(name)
    },
    matches: selector => selector === "form",
    querySelector: selector => fields[selector],
    addEventListener() {}
  };
  let components;
  const document = {
    querySelectorAll: () => [root],
    body: { addEventListener() {} }
  };
  const CodeMirror = {
    fromTextArea: area => ({
      getValue: () => area.value,
      setValue: value => { area.value = value; },
      refresh() {},
      save() {}
    })
  };
  const grapesjs = {
    init: options => {
      components = options.components;
      return {
        getWrapper: () => ({ getInnerHTML: () => components }),
        getCss: () => "",
        refresh() {},
        destroy() {}
      };
    }
  };
  vm.runInNewContext(designer, { document, CodeMirror, grapesjs, window: {} });
  toggle.click();
  const visual = components;
  toggle.click();
  return { visual, template: template.value, styles: styles.value };
}

const visualCases = [
  {
    name: "ordinary script",
    source: `<html><body><p>Before</p><script>const value = left < right && other > limit;</script><p>After</p></body></html>`,
    visual: /^<p>Before<\/p><template data-yago-preserved-script="yago-preserved-markup-\d+-marker:0"><\/template><p>After<\/p>$/
  },
  {
    name: "closing whitespace and attributes",
    source: `<html><body><p>Before</p><ScRiPt>const value = 1;</sCrIpT\t\n data-note="a>b"><p>After</p></body></html>`,
    visual: /^<p>Before<\/p><template data-yago-preserved-script="yago-preserved-markup-\d+-marker:0"><\/template><p>After<\/p>$/
  },
  {
    name: "closing slash",
    source: `<html><body><p>Before</p><script>const value = 2;</script/><p>After</p></body></html>`,
    visual: /^<p>Before<\/p><template data-yago-preserved-script="yago-preserved-markup-\d+-marker:0"><\/template><p>After<\/p>$/
  },
  {
    name: "quoted opening attributes",
    source: `<html><body><p>Before</p><script data-note="a > </script> b" data-other='c>d'>const value = 3;</script><p>After</p></body></html>`,
    visual: /^<p>Before<\/p><template data-yago-preserved-script="yago-preserved-markup-\d+-marker:0"><\/template><p>After<\/p>$/
  },
  {
    name: "custom element before a script",
    source: `<html><body><script-widget>Text</script-widget><script>const value = 1;</script></body></html>`,
    visual: /^<script-widget>Text<\/script-widget><template data-yago-preserved-script="yago-preserved-markup-\d+-marker:0"><\/template>$/
  },
  {
    name: "scripts in the head and body",
    source: `<html><head><script src="/script.js"></script></head><body><p>Content</p><script>const value = 1;</script></body></html>`,
    visual: /^<p>Content<\/p><template data-yago-preserved-script="yago-preserved-markup-\d+-marker:1"><\/template>$/
  }
];

test("visual editing preserves scripts without exposing them to the canvas", async t => {
  for (const { name, source, visual } of visualCases) {
    await t.test(name, () => {
      const result = visualRoundTrip(source);
      assert.match(result.visual, visual);
      assert.equal(result.template, source);
      assert.equal(result.styles, "body { color: teal; }");
    });
  }
});
