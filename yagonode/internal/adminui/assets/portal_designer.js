/* Portal design tabs (ADR-0033): progressively enhances each design form's
   plain textareas with a CodeMirror Handlebars/CSS editor and an optional
   GrapesJS visual canvas. Without JavaScript the textareas submit as-is. */
(function () {
  "use strict";

  var CSS_START = "/* grapes:start */";
  var CSS_END = "/* grapes:end */";

  function visualComponents(editor) {
    var wrapper = editor.getWrapper();
    if (wrapper && typeof wrapper.getInnerHTML === "function") {
      return wrapper.getInnerHTML();
    }
    return editor.getHtml();
  }

  function splitPortalStyles(existing) {
    var start = existing.indexOf(CSS_START);
    var contentStart = start + CSS_START.length;
    var end = start >= 0 ? existing.indexOf(CSS_END, contentStart) : -1;
    if (start < 0 || end < contentStart) {
      return {
        frame: existing,
        visual: "",
        before: null,
        after: null
      };
    }

    return {
      frame: existing.slice(0, start) + existing.slice(end + CSS_END.length),
      visual: existing.slice(contentStart, end).replace(/^\r?\n|\r?\n$/g, ""),
      before: existing.slice(0, start),
      after: existing.slice(end + CSS_END.length)
    };
  }

  function mergeGrapesCss(existing, generated) {
    var parts = splitPortalStyles(existing);
    var visual = (generated || "").replace(/^\s+|\s+$/g, "");
    var block = visual ? CSS_START + "\n" + visual + "\n" + CSS_END : "";
    if (parts.before !== null) {
      return parts.before + block + parts.after;
    }
    if (!block) {
      return existing;
    }
    return existing + (existing && !/\r?\n$/.test(existing) ? "\n" : "") + block + "\n";
  }

  function initDesigner(root) {
    if (root.classList.contains("designer-ready")) {
      return;
    }
    var form = root.matches("form") ? root : root.querySelector("form");
    var tplArea = root.querySelector("textarea[data-designer-template]");
    var cssArea = root.querySelector("textarea[data-designer-styles]");
    var canvas = root.querySelector(".designer-canvas");
    var toggle = root.querySelector(".designer-toggle");
    var alert = root.querySelector(".designer-visual-alert");
    if (!form || !tplArea || !cssArea || !canvas || !toggle || !alert ||
        typeof CodeMirror === "undefined") {
      return;
    }
    root.classList.add("designer-ready");

    var tplCM = CodeMirror.fromTextArea(tplArea, {
      mode: { name: "handlebars", base: "text/html" },
      lineNumbers: true,
      lineWrapping: true,
      viewportMargin: 30
    });
    var cssCM = CodeMirror.fromTextArea(cssArea, {
      mode: "css",
      lineNumbers: true,
      lineWrapping: true,
      viewportMargin: 30
    });

    var grapes = null;
    var docParts = null;
    var visual = false;
    if (typeof grapesjs !== "undefined") {
      toggle.hidden = false;
    }

    function syncFromVisual() {
      if (!grapes || !docParts) {
        return;
      }
      tplCM.setValue(window.yagoPortalScriptPreservation.restore(
        visualComponents(grapes), docParts
      ));
      cssCM.setValue(mergeGrapesCss(
        cssCM.getValue(),
        grapes.getCss({ avoidProtected: true, keepUnusedStyles: true }) || ""
      ));
    }

    function enterVisual() {
      if (typeof grapesjs === "undefined") {
        return;
      }
      var preservedScripts = window.yagoPortalScriptPreservation.preserve(tplCM.getValue());
      if (preservedScripts.error) {
        alert.textContent = preservedScripts.error === "script" ?
          "Complete the script element before you open the visual editor." :
          "The visual editor cannot preserve this markup. Use the code editor.";
        alert.hidden = false;
        return;
      }
      alert.textContent = "";
      alert.hidden = true;
      docParts = preservedScripts;
      var styleParts = splitPortalStyles(cssCM.getValue());
      var plugins = [];
      if (typeof window["grapesjs-preset-webpage"] !== "undefined") {
        var webpagePreset = window["grapesjs-preset-webpage"];
        var webpagePlugin = typeof webpagePreset === "function" ?
          webpagePreset : webpagePreset.default;
        plugins.push(function (editor) {
          webpagePlugin(editor, { useCustomTheme: false });
        });
      }
      grapes = grapesjs.init({
        container: canvas,
        height: "480px",
        fromElement: false,
        components: docParts.body,
        style: styleParts.visual,
        protectedCss: "",
        canvas: { frameStyle: styleParts.frame },
        cssIcons: "/admin/assets/vendor/font-awesome.min.css?v=4.7.0",
        storageManager: false,
        plugins: plugins
      });
      visual = true;
      root.classList.add("designer-visual");
      canvas.setAttribute("aria-hidden", "false");
      toggle.textContent = "Code editor";
      grapes.refresh();
    }

    function leaveVisual() {
      syncFromVisual();
      visual = false;
      root.classList.remove("designer-visual");
      canvas.setAttribute("aria-hidden", "true");
      toggle.textContent = "Visual editor";
      grapes.destroy();
      grapes = null;
      docParts = null;
      canvas.textContent = "";
      tplCM.refresh();
      cssCM.refresh();
    }

    toggle.addEventListener("click", function () {
      if (visual) {
        leaveVisual();
      } else {
        enterVisual();
      }
    });

    form.addEventListener("submit", function () {
      if (visual) {
        syncFromVisual();
      }
      tplCM.save();
      cssCM.save();
    });
  }

  function initAll() {
    var roots = document.querySelectorAll("[data-designer]");
    for (var i = 0; i < roots.length; i++) {
      initDesigner(roots[i]);
    }
  }

  initAll();
  document.body.addEventListener("htmx:afterSwap", initAll);
})();
