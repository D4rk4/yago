"use strict";

const assert = require("node:assert/strict");
const { spawnSync } = require("node:child_process");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const designer = fs.readFileSync(path.join(__dirname, "assets/portal_designer.js"), "utf8");
const preservation = fs.readFileSync(path.join(__dirname, "assets/portal_script_preservation.js"), "utf8");
const initialStyles = "body { color: teal; }";

function visualRoundTrip(source, replacement, generatedComponents) {
  const template = { value: source };
  const styles = { value: initialStyles };
  const toggle = { addEventListener: (_, listener) => { toggle.click = listener; } };
  const canvas = { setAttribute() {} };
  const alert = { hidden: true, textContent: "" };
  const fields = {
    "textarea[data-designer-template]": template,
    "textarea[data-designer-styles]": styles,
    ".designer-canvas": canvas,
    ".designer-toggle": toggle,
    ".designer-visual-alert": alert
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
  let starts = 0;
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
      starts++;
      components = options.components;
      return {
        getWrapper: () => ({ getInnerHTML: () => generatedComponents === undefined ? components : generatedComponents }),
        getCss: () => "",
        refresh() {},
        destroy() {}
      };
    }
  };
  const context = vm.createContext({ document, CodeMirror, grapesjs, window: {} });
  vm.runInContext(preservation, context);
  vm.runInContext(designer, context);
  toggle.click();
  const first = { visual: components, starts, template: template.value, styles: styles.value,
    alert: alert.textContent, alertHidden: alert.hidden, visualMode: classes.has("designer-visual") };
  if (replacement !== undefined) {
    template.value = replacement;
    toggle.click();
  }
  if (classes.has("designer-visual")) {
    toggle.click();
  }
  return { ...first, finalTemplate: template.value, finalStyles: styles.value,
    finalStarts: starts, finalAlert: alert.textContent, finalAlertHidden: alert.hidden };
}

const marker = '<template data-yago-preserved-script="yago-preserved-markup-0-marker:0"></template>';
const visualCases = [
  {
    name: "ordinary script",
    source: `<html><body><p>Before</p><script>const value = left < right && other > limit;</script><p>After</p></body></html>`,
    visual: `<p>Before</p>${marker}<p>After</p>`
  },
  {
    name: "marker token does not collide with source",
    source: `<html><body><p>yago-preserved-markup-0-marker</p><script>safe()</script></body></html>`,
    visual: `<p>yago-preserved-markup-0-marker</p>${marker.replace("markup-0-marker", "markup-1-marker")}`
  },
  {
    name: "normal select",
    source: `<html><body><select><option>First</option><option>Second</option></select><script>safe()</script></body></html>`,
    visual: `<select><option>First</option><option>Second</option></select>${marker}`
  },
  {
    name: "raw text after a closed select",
    source: `<html><body><select><option>First</option></select><title>Text</title><script>safe()</script></body></html>`,
    visual: `<select><option>First</option></select><title>Text</title>${marker}`
  },
  {
    name: "closing whitespace and attributes",
    source: `<html><body><p>Before</p><ScRiPt>const value = 1;</sCrIpT\t\n data-note="a>b"><p>After</p></body></html>`,
    visual: `<p>Before</p>${marker}<p>After</p>`
  },
  {
    name: "closing slash",
    source: `<html><body><p>Before</p><script>const value = 2;</script/><p>After</p></body></html>`,
    visual: `<p>Before</p>${marker}<p>After</p>`
  },
  {
    name: "quoted opening attributes",
    source: `<html><body><p>Before</p><script data-note="a > </script> b" data-other='c>d'>const value = 3;</script><p>After</p></body></html>`,
    visual: `<p>Before</p>${marker}<p>After</p>`
  },
  {
    name: "custom element before a script",
    source: `<html><body><script-widget>Text</script-widget><script>const value = 1;</script></body></html>`,
    visual: `<script-widget>Text</script-widget>${marker}`
  },
  {
    name: "scripts in the head and body",
    source: `<html><head><script src="/script.js"></script></head><body><p>Content</p><script>const value = 1;</script></body></html>`,
    visual: `<p>Content</p>${marker.replace(":0", ":1")}`
  },
  {
    name: "script-looking text in a quoted attribute",
    source: `<html><body><p title="<script data-note='unfinished'">Text</p><script>safe()</script></body></html>`,
    visual: `<p title="<script data-note='unfinished'">Text</p>${marker}`
  },
  {
    name: "script-looking text in comments",
    source: `<html><body><!-- <script> incomplete --><p>Text</p><script>safe()</script></body></html>`,
    visual: `<!-- <script> incomplete --><p>Text</p>${marker}`
  },
  {
    name: "script-looking text in raw text and escapable raw text",
    source: `<html><body><style>.x{content:'<script>'}</style><textarea><script></textarea><script>safe()</script></body></html>`,
    visual: `<style>.x{content:'<script>'}</style><textarea><script></textarea>${marker}`
  },
  {
    name: "unquoted opening and closing values contain quotes",
    source: `<html><body><script data-note=x">safe()</script data-note=y'><p>After</p></body></html>`,
    visual: `${marker}<p>After</p>`
  },
  {
    name: "escaped script data closes at its actual end tag",
    source: `<html><body><script><!--<script>inner</script>outer--></script><p>After</p></body></html>`,
    visual: `${marker}<p>After</p>`
  },
  {
    name: "escaped script closes without entering double-escaped data",
    source: `<html><body><script><!--<script-widget>text</script><p>After</p></body></html>`,
    visual: `${marker}<p>After</p>`
  },
  {
    name: "double-escaped dash-dash greater-than returns to script data",
    source: `<html><body><script><!--<script>inner--></script><p>After</p></body></html>`,
    visual: `${marker}<p>After</p>`
  },
  {
    name: "malformed comment terminator",
    source: `<html><body><!-- hidden --!><script>safe()</script></body></html>`,
    visual: `<!-- hidden --!>${marker}`
  },
  {
    name: "unquoted ordinary attribute contains a quote",
    source: `<html><body><div data-x=abc"def><script>safe()</script></div></body></html>`,
    visual: `<div data-x=abc"def>${marker}</div>`
  },
  {
    name: "double-escaped end text does not parse attributes",
    source: `<html><body><script><!--<ScRiPt>one</sCrIpT data-x="a>b">two</script><p>After</p></body></html>`,
    visual: `${marker}<p>After</p>`
  },
  {
    name: "unrecognized escaped name does not enter double-escaped state",
    source: `<html><body><script><!--<script=oops>one</script><p>After</p></body></html>`,
    visual: `${marker}<p>After</p>`
  },
  {
    name: "script data ignores JavaScript quotes",
    source: `<html><body><script>"</script>"<p>After</p></body></html>`,
    visual: `${marker}"<p>After</p>`
  },
  {
    name: "HTML self-closing script starts script data",
    source: `<html><body><script/>one</script><p>After</p></body></html>`,
    visual: `${marker}<p>After</p>`
  },
  {
    name: "noscript without script-looking text",
    source: `<html><body><noscript>Text</noscript><script>safe()</script></body></html>`,
    visual: `<noscript>Text</noscript>${marker}`
  },
  {
    name: "plaintext consumes script-looking text",
    source: `<plaintext><script>not a tag</script>`,
    visual: `<plaintext><script>not a tag</script>`
  },
  {
    name: "body-looking text in a comment does not split the document",
    source: `<!-- <body>fake</body> --><html><body><p>Real</p><script>safe()</script></body></html>`,
    visual: `<p>Real</p>${marker}`
  },
  {
    name: "body start with a quoted greater-than",
    source: `<html><body title="a>b"><p>Real</p><script>safe()</script></body></html>`,
    visual: `<p>Real</p>${marker}`
  },
  {
    name: "body end-looking text in an attribute",
    source: `<html><body><div title="</body>">Real</div><script>safe()</script></body></html>`,
    visual: `<div title="</body>">Real</div>${marker}`
  },
  {
    name: "body end with attributes",
    source: `<html><body><p>Real</p><script>safe()</script></body data-x="a>b"></html>`,
    visual: `<p>Real</p>${marker}`
  },
  {
    name: "harmless SVG with title and integration point",
    source: `<html><body><svg viewBox="0 0 1 1"><title>Icon</title><foreignObject><p>Text</p></foreignObject><circle/></svg><script>safe()</script></body></html>`,
    visual: `<svg viewBox="0 0 1 1"><title>Icon</title><foreignObject><p>Text</p></foreignObject><circle/></svg>${marker}`
  },
  {
    name: "harmless MathML and nested foreign roots",
    source: `<html><body><math><mi>x</mi><svg><title>Icon</title></svg></math><script>safe()</script></body></html>`,
    visual: `<math><mi>x</mi><svg><title>Icon</title></svg></math>${marker}`
  },
  {
    name: "harmless foreign integration-point style",
    source: `<html><body><svg><foreignObject><style>p { color: teal; }</style><p>Text</p></foreignObject></svg><script>safe()</script></body></html>`,
    visual: `<svg><foreignObject><style>p { color: teal; }</style><p>Text</p></foreignObject></svg>${marker}`
  },
  {
    name: "foreign title adjacent to a complete comment",
    source: `<html><body><svg><!-- plain --><title>Icon</title><circle/></svg><script>safe()</script></body></html>`,
    visual: `<svg><!-- plain --><title>Icon</title><circle/></svg>${marker}`
  },
  {
    name: "foreign plaintext without boundary candidates",
    source: `<svg><plaintext>plain text`,
    visual: `<svg><plaintext>plain text`
  },
  {
    name: "harmless foreign CDATA",
    source: `<html><body><svg><![CDATA[plain text]]><circle/></svg><script>safe()</script></body></html>`,
    visual: `<svg><![CDATA[plain text]]><circle/></svg>${marker}`
  },
  {
    name: "self-closing SVG before HTML script",
    source: `<html><body><svg data=x /><script>safe()</script></body></html>`,
    visual: `<svg data=x />${marker}`
  }
];

const refusedCases = [
  { name: "unfinished start name", source: `<html><body><script` },
  { name: "unfinished start attribute", source: `<html><body><script data-note="value` },
  { name: "unfinished script body", source: `<html><body><script>safe()` },
  { name: "unfinished end attribute", source: `<html><body><script>safe()</script data-note="value` },
  { name: "unfinished double-escaped script", source: `<html><body><script><!--<script>inner</script>` }
];

const contextCases = [
  { name: "noscript parser context", source: `<html><body><noscript><script>safe()</script></noscript></body></html>` },
  { name: "noscript markup", source: `<html><body><noscript><p>Text</p></noscript><script>safe()</script></body></html>` },
  { name: "noscript textarea contains an apparent end", source: `<html><body><noscript><textarea> </noscript></noscript><script>inert()</script></body></html>` }
];

const selectCases = [
  { name: "select title", source: `<html><body><select><title>text <script>first()</script></title></select><script>second()</script></body></html>` },
  { name: "select style", source: `<select><style>text <script>first()</script></style></select><script>second()</script>` },
  { name: "select xmp", source: `<select><xmp>text <script>first()</script></xmp></select><script>second()</script>` },
  { name: "select iframe", source: `<select><iframe>text <script>first()</script></iframe></select><script>second()</script>` },
  { name: "select plaintext", source: `<select><plaintext>text <script>first()</script></select><script>second()</script>` },
  { name: "select CDATA-looking declaration", source: `<select><![CDATA[ > <style> ]]></select><script>safe()</script>` },
  { name: "self-closing select remains open", source: `<select/><title>text <script>first()</script></title></select>` },
  { name: "slash in select attribute remains open", source: `<select data=x/><title>text <script>first()</script></title></select>` },
  { name: "select comment does not close it", source: `<select><!-- </select> --><title>text <script>first()</script></title></select>` },
  { name: "select option before ambiguous title", source: `<select><option>one</option><title>text <script>first()</script></title></select>` },
  { name: "nested select keeps the conservative guard", source: `<select><select></select><title>text <script>first()</script></title></select>` }
];

const foreignCases = [
  { name: "slash in an unquoted SVG attribute is not self-closing", source: `<body><svg data=x/><script/><circle/></svg><script>safe()</script></body>` },
  { name: "SVG self-closing script", source: `<svg><script/><circle/></svg><script>safe()</script>` },
  { name: "SVG CDATA", source: `<svg><![CDATA[<script>text</script>]]></svg><script>safe()</script>` },
  { name: "SVG HTML integration point", source: `<svg><foreignObject><script>safe()</script></foreignObject></svg>` },
  { name: "foreign root-looking text in integration-point style", source: `<html><body><svg><foreignObject><style>before </svg><script></style></foreignObject></svg><script>safe()</script></body></html>` },
  { name: "foreign integration-point plaintext", source: `<html><body><svg><foreignObject><plaintext>hello </svg><script>inert()</script> end` },
  { name: "foreign breakout plaintext", source: `<html><body><svg><div><plaintext>hello </svg><script>inert()</script> end` },
  { name: "foreign title with an unfinished comment", source: `<html><body><svg><title><!-- x <!-- ></title></svg><script>inert()</script></body></html>` },
  { name: "foreign title with nested markup", source: `<html><body><svg><title><b>Icon</b></title></svg><script>safe()</script></body></html>` },
  { name: "unclosed foreign title before markup", source: `<svg><title>Icon<circle/></svg><script>safe()</script>` },
  { name: "MathML script", source: `<math><mi><script>safe()</script></mi></math>` },
  { name: "foreign CDATA with nested markup", source: `<svg><![CDATA[<circle/>]]></svg><script>safe()</script>` },
  { name: "integration point with foreign CDATA-looking text", source: `<html><body><svg><foreignObject><![CDATA[ > <style> ]]></foreignObject></svg><script>inert()</script></body></html>` },
  { name: "unclosed foreign CDATA before markup", source: `<svg><![CDATA[text </svg><script>safe()</script>` },
  { name: "foreign CDATA with script-looking text", source: `<svg><![CDATA[<script>text</script>]]></svg>` },
  { name: "HTML integration point with CDATA-looking text", source: `<svg><foreignObject><![CDATA[ > <script>safe()</script> ]]></foreignObject></svg>` },
  { name: "foreign root ends inside ambiguous CDATA", source: `<svg><foreignObject><![CDATA[ > </foreignObject></svg><script>safe()</script> ]]><p>After</p>` }
];

if (process.argv[2] === "--hostile") {
  const kind = process.argv[3];
  const hostileMarkers = '<template data-yago-preserved-script="yago-preserved-markup-0-marker:0">'.repeat(20000);
  const cases = {
    start: { source: "<script ".repeat(32768), starts: 0 },
    end: { source: "<script>" + "</script data=x".repeat(17476), starts: 0 },
    body: { source: "<body>".repeat(43690), starts: 1 },
    foreign: { source: "<svg><title>Icon</title><![CDATA[plain]]></svg>".repeat(8000), starts: 1 },
    foreignUnclosed: { source: "<svg><![CDATA[" + "plain".repeat(50000) + "<circle/>", starts: 0 },
    marker: {
      source: `<html><body><script>safe()</script></body></html>`,
      generated: hostileMarkers,
      expected: `<html><body>${hostileMarkers}<script>safe()</script></body></html>`,
      starts: 1
    }
  };
  const entry = cases[kind];
  const result = visualRoundTrip(entry.source, undefined, entry.generated);
  assert.equal(result.starts, entry.starts);
  assert.equal(result.template, entry.source);
  assert.equal(result.styles, initialStyles);
  assert.equal(result.finalStyles, initialStyles);
  if (kind === "body" || kind === "marker") {
    assert.equal(result.finalTemplate, entry.expected || entry.source);
  }
} else {
  test("visual editing preserves scripts without exposing them to the canvas", async t => {
    for (const { name, source, visual } of visualCases) {
      await t.test(name, () => {
        const result = visualRoundTrip(source);
        assert.equal(result.starts, 1);
        assert.equal(result.visual, visual);
        assert.equal(result.template, source);
        assert.equal(result.finalTemplate, source);
        assert.equal(result.styles, initialStyles);
        assert.equal(result.finalStyles, initialStyles);
        assert.equal(result.alertHidden, true);
      });
    }
  });

  test("visual editing restores normalized and missing markers", async t => {
    const source = `<html><body><p>Before</p><script>safe()</script><p>After</p></body></html>`;
    const cases = [
      {
        name: "normalized marker",
        generated: `<p>Before</p><TeMpLaTe class="block" data-yago-preserved-script='yago-preserved-markup-0-marker:0'></tEmPlAtE><p>After</p>`,
        expected: source
      },
      {
        name: "duplicate and unknown markers",
        generated: `${marker}${marker}<template data-yago-preserved-script="yago-preserved-markup-9-marker:0"></template>`,
        expected: `<html><body><script>safe()</script><template data-yago-preserved-script="yago-preserved-markup-9-marker:0"></template></body></html>`
      },
      {
        name: "missing marker",
        generated: `<p>After</p>`,
        expected: `<html><body><p>After</p><script>safe()</script></body></html>`
      },
      {
        name: "multiple duplicate and missing markers",
        source: `<html><body><script>first()</script><script>second()</script><script>third()</script></body></html>`,
        generated: `${marker.replace(":0", ":1")}${marker.replace(":0", ":1")}`,
        expected: `<html><body><script>second()</script><script>first()</script><script>third()</script></body></html>`
      },
      {
        name: "missing marker with a noncanonical body end",
        generated: `<p>After</p>`,
        source: `<html><body><p>Before</p><script>safe()</script></body data-x="a>b"></html>`,
        expected: `<html><body><p>After</p><script>safe()</script></body data-x="a>b"></html>`
      },
      {
        name: "missing marker with body-looking text in an attribute",
        generated: `<p title="</body>">After</p>`,
        expected: `<html><body><p title="</body>">After</p><script>safe()</script></body></html>`
      }
    ];
    for (const entry of cases) {
      await t.test(entry.name, () => {
        const result = visualRoundTrip(entry.source || source, undefined, entry.generated);
        assert.equal(result.finalTemplate, entry.expected);
        assert.equal(result.finalStyles, initialStyles);
      });
    }
  });

  test("visual editing refuses an unfinished script without changing either editor", async t => {
    for (const { name, source } of refusedCases) {
      await t.test(name, () => {
        const result = visualRoundTrip(source);
        assert.equal(result.starts, 0);
        assert.equal(result.visualMode, false);
        assert.equal(result.template, source);
        assert.equal(result.finalTemplate, source);
        assert.equal(result.styles, initialStyles);
        assert.equal(result.finalStyles, initialStyles);
        assert.equal(result.alertHidden, false);
        assert.equal(result.alert, "Complete the script element before you open the visual editor.");
      });
    }
  });

  test("visual editing refuses parser-dependent script contexts without changing either editor", async t => {
    for (const { name, source } of contextCases) {
      await t.test(name, () => {
        const result = visualRoundTrip(source);
        assert.equal(result.starts, 0);
        assert.equal(result.visualMode, false);
        assert.equal(result.template, source);
        assert.equal(result.finalTemplate, source);
        assert.equal(result.styles, initialStyles);
        assert.equal(result.finalStyles, initialStyles);
        assert.equal(result.alertHidden, false);
        assert.equal(result.alert, "The visual editor cannot preserve this markup. Use the code editor.");
      });
    }
  });

  test("visual editing refuses ambiguous select markup without changing either editor", async t => {
    for (const { name, source } of selectCases) {
      await t.test(name, () => {
        const result = visualRoundTrip(source);
        assert.equal(result.starts, 0);
        assert.equal(result.visualMode, false);
        assert.equal(result.template, source);
        assert.equal(result.finalTemplate, source);
        assert.equal(result.styles, initialStyles);
        assert.equal(result.finalStyles, initialStyles);
        assert.equal(result.alertHidden, false);
        assert.equal(result.alert, "The visual editor cannot preserve this markup. Use the code editor.");
      });
    }
  });

  test("visual editing refuses foreign markup without changing either editor", async t => {
    for (const { name, source } of foreignCases) {
      await t.test(name, () => {
        const result = visualRoundTrip(source);
        assert.equal(result.starts, 0);
        assert.equal(result.visualMode, false);
        assert.equal(result.template, source);
        assert.equal(result.finalTemplate, source);
        assert.equal(result.styles, initialStyles);
        assert.equal(result.finalStyles, initialStyles);
        assert.equal(result.alertHidden, false);
        assert.equal(result.alert, "The visual editor cannot preserve this markup. Use the code editor.");
      });
    }
  });

  test("visual editing can start after an unfinished script is corrected", async t => {
    const cases = [{
      name: "complete script after refusal",
      source: refusedCases[2].source,
      corrected: `<html><body><script>safe()</script></body></html>`
    }];
    for (const entry of cases) {
      await t.test(entry.name, () => {
        const result = visualRoundTrip(entry.source, entry.corrected);
        assert.equal(result.starts, 0);
        assert.equal(result.template, entry.source);
        assert.equal(result.finalStarts, 1);
        assert.equal(result.finalTemplate, entry.corrected);
        assert.equal(result.finalStyles, initialStyles);
        assert.equal(result.finalAlertHidden, true);
        assert.equal(result.finalAlert, "");
      });
    }
  });

  test("hostile markup candidates finish within the time budget", async t => {
    for (const kind of ["start", "end", "body", "foreign", "foreignUnclosed", "marker"]) {
      await t.test(kind, () => {
        const child = spawnSync(process.execPath, [__filename, "--hostile", kind], {
          encoding: "utf8", timeout: 7000
        });
        assert.ifError(child.error);
        assert.equal(child.status, 0, child.stderr);
      });
    }
  });
}
