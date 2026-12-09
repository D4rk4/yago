(function () {
  "use strict";

  function space(character) {
    return character === " " || character === "\t" || character === "\n" ||
      character === "\r" || character === "\f";
  }

  function delimiter(character) {
    return space(character) || character === "/" || character === ">";
  }

  function letter(character) {
    return character >= "A" && character <= "Z" ||
      character >= "a" && character <= "z";
  }

  function tagEnd(source, position, tag) {
    var state = "name";
    var quote = "";
    while (position < source.length) {
      var character = source[position++];
      if (state === "quoted") {
        if (character === quote) {
          state = "after-value";
        }
      } else if (state === "before-value") {
        if (character === '"' || character === "'") {
          quote = character;
          state = "quoted";
        } else if (character === ">") {
          return position;
        } else if (!space(character)) {
          state = "unquoted";
        }
      } else if (state === "unquoted") {
        if (character === ">") {
          return position;
        }
        if (space(character)) {
          state = "before-name";
        }
      } else if (state === "name") {
        if (character === ">") {
          return position;
        }
        if (space(character)) {
          state = "before-name";
        } else if (character === "/") {
          state = "slash";
        }
      } else if (state === "attribute") {
        if (character === ">") {
          return position;
        }
        if (character === "=") {
          state = "before-value";
        } else if (space(character)) {
          state = "after-name";
        } else if (character === "/") {
          state = "slash";
        }
      } else if (state === "after-name") {
        if (character === ">") {
          return position;
        }
        if (character === "=") {
          state = "before-value";
        } else if (character === "/") {
          state = "slash";
        } else if (!space(character)) {
          state = "attribute";
        }
      } else if (state === "slash" && character === ">") {
        if (tag) {
          tag.selfClosing = true;
        }
        return position;
      } else {
        if (character === ">") {
          return position;
        }
        if (character === "/") {
          state = "slash";
        } else if (!space(character)) {
          state = "attribute";
        } else {
          state = "before-name";
        }
      }
    }
    return -1;
  }

  function commentEnd(source, position) {
    var state = "start";
    while (position < source.length) {
      var character = source[position++];
      if (state === "start") {
        if (character === ">") {
          return position;
        }
        state = character === "-" ? "start-dash" : "comment";
      } else if (state === "start-dash") {
        if (character === ">") {
          return position;
        }
        state = character === "-" ? "end" : "comment";
      } else if (state === "comment") {
        if (character === "-") {
          state = "dash";
        }
      } else if (state === "dash") {
        state = character === "-" ? "end" : "comment";
      } else if (state === "end") {
        if (character === ">") {
          return position;
        }
        if (character === "!") {
          state = "bang";
        } else if (character !== "-") {
          state = "comment";
        }
      } else {
        if (character === ">") {
          return position;
        }
        state = character === "-" ? "dash" : "comment";
      }
    }
    return position;
  }

  function closingTag(source, position, name) {
    var end = position + 2 + name.length;
    return source[position] === "<" && source[position + 1] === "/" &&
      source.slice(position + 2, end).toLowerCase() === name && delimiter(source[end]);
  }

  function rawTextEnd(source, position, name) {
    while (position < source.length) {
      if (closingTag(source, position, name)) {
        return tagEnd(source, position + 2 + name.length);
      }
      position++;
    }
    return -1;
  }

  function ambiguousTextEnd(source, position, name) {
    var next = source.indexOf("<", position);
    if (next < 0) {
      return source.length;
    }
    if (!name || !closingTag(source, next, name)) {
      return -1;
    }
    return tagEnd(source, next + 2 + name.length);
  }

  function scriptEnd(source, position) {
    var state = "data";
    var dashes = 0;
    while (position < source.length) {
      var character = source[position];
      if (state !== "double" && closingTag(source, position, "script")) {
        return tagEnd(source, position + 8);
      }
      if (state === "data") {
        if (source.slice(position, position + 4) === "<!--") {
          state = "escaped";
          dashes = 2;
          position += 4;
        } else {
          position++;
        }
        continue;
      }
      if (character === "<") {
        var nameStart = position + (state === "double" ? 2 : 1);
        var doubleEnd = state === "double" && source[position + 1] === "/";
        if ((state === "escaped" || doubleEnd) &&
            source.slice(nameStart, nameStart + 6).toLowerCase() === "script" &&
            delimiter(source[nameStart + 6])) {
          state = state === "double" ? "escaped" : "double";
          position = nameStart + 7;
        } else {
          position++;
        }
        dashes = 0;
      } else {
        if (character === "-") {
          dashes = Math.min(dashes + 1, 2);
        } else {
          if (character === ">" && dashes === 2) {
            state = "data";
          }
          dashes = 0;
        }
        position++;
      }
    }
    return -1;
  }

  function rawText(name) {
    return name === "title" || name === "textarea" || name === "style" ||
      name === "xmp" || name === "iframe" || name === "noembed" ||
      name === "noframes" || name === "noscript";
  }

  function sourceRanges(source) {
    var scripts = [];
    var bodyStart = -1;
    var bodyEnd = -1;
    var foreign = [];
    var selectDepth = 0;
    var position = 0;
    while (position < source.length) {
      if (source[position] !== "<") {
        position++;
        continue;
      }
      if (source.slice(position, position + 4) === "<!--") {
        position = commentEnd(source, position + 4);
        continue;
      }
      if (selectDepth && source.slice(position, position + 9) === "<![CDATA[") {
        return { error: "context" };
      }
      if (foreign.length && source.slice(position, position + 9) === "<![CDATA[") {
        var cdataEnd = source.indexOf("]]>", position + 9);
        var cdataLimit = cdataEnd < 0 ? source.length : cdataEnd;
        var cdataMarkup = source.indexOf("<", position + 9);
        if (cdataMarkup >= 0 && cdataMarkup < cdataLimit) {
          return { error: "foreign" };
        }
        position = cdataEnd < 0 ? source.length : cdataEnd + 3;
        continue;
      }
      var next = source[position + 1];
      if (next === "!" || next === "?" || next === "/" &&
          !letter(source[position + 2]) && source[position + 2] !== ">") {
        var declarationEnd = source.indexOf(">", position + 2);
        position = declarationEnd < 0 ? source.length : declarationEnd + 1;
        continue;
      }
      var closing = next === "/";
      var nameStart = position + (closing ? 2 : 1);
      if (!letter(source[nameStart])) {
        position++;
        continue;
      }
      var nameEnd = nameStart;
      while (nameEnd < source.length && !delimiter(source[nameEnd])) {
        nameEnd++;
      }
      var name = source.slice(nameStart, nameEnd).toLowerCase();
      if (selectDepth && !closing && (rawText(name) || name === "plaintext")) {
        return { error: "context" };
      }
      if (!closing && foreign.length && name === "script") {
        return { error: "foreign" };
      }
      var tag = { selfClosing: false };
      var end = tagEnd(source, nameEnd, tag);
      if (end < 0) {
        return !closing && name === "script" ? { error: "script" } :
          { scripts: scripts, bodyStart: bodyStart, bodyEnd: bodyEnd };
      }
      if (name === "select") {
        if (closing) {
          selectDepth = Math.max(0, selectDepth - 1);
        } else {
          selectDepth++;
        }
      }
      if (foreign.length || !closing && (name === "svg" || name === "math")) {
        if (foreign.length && !closing && (rawText(name) || name === "plaintext")) {
          var foreignEnd = ambiguousTextEnd(source, end, name === "plaintext" ? "" : name);
          if (foreignEnd < 0) {
            return { error: "foreign" };
          }
          position = foreignEnd;
          continue;
        }
        if (!closing && (name === "svg" || name === "math") && !tag.selfClosing) {
          foreign.push(name);
        } else if (closing && name === foreign[foreign.length - 1]) {
          foreign.pop();
        }
        position = end;
      } else if (!closing && name === "script") {
        var scriptClose = scriptEnd(source, end);
        if (scriptClose < 0) {
          return { error: "script" };
        }
        scripts.push({ start: position, end: scriptClose });
        position = scriptClose;
      } else if (!closing && name === "plaintext") {
        position = source.length;
      } else if (!closing && name === "noscript") {
        var noscriptEnd = ambiguousTextEnd(source, end, name);
        if (noscriptEnd < 0) {
          return { error: "context" };
        }
        position = noscriptEnd;
      } else if (!closing && rawText(name)) {
        var rawClose = rawTextEnd(source, end, name);
        position = rawClose < 0 ? source.length : rawClose;
      } else {
        if (name === "body") {
          if (!closing && bodyStart < 0) {
            bodyStart = end;
          } else if (closing && bodyStart >= 0 && bodyEnd < 0) {
            bodyEnd = position;
          }
        }
        position = end;
      }
    }
    return { scripts: scripts, bodyStart: bodyStart, bodyEnd: bodyEnd };
  }

  function tokenFor(source) {
    var used = Object.create(null);
    var pattern = /yago-preserved-markup-(\d+)-marker/g;
    var match = null;
    while ((match = pattern.exec(source)) !== null) {
      used[match[1]] = true;
    }
    var sequence = 0;
    while (used[sequence]) {
      sequence++;
    }
    return "yago-preserved-markup-" + sequence + "-marker";
  }

  function preserve(source) {
    var ranges = sourceRanges(source);
    if (ranges.error) {
      return ranges;
    }
    var token = tokenFor(source);
    var blocks = [];
    var sections = [[], [], []];
    var hasBody = ranges.bodyStart >= 0 && ranges.bodyEnd >= ranges.bodyStart;
    var position = 0;
    var section = 0;
    var boundaries = hasBody ? [ranges.bodyStart, ranges.bodyEnd, source.length] : [source.length];
    for (var index = 0; index < ranges.scripts.length; index++) {
      var script = ranges.scripts[index];
      while (section < boundaries.length - 1 && script.start >= boundaries[section]) {
        sections[section].push(source.slice(position, boundaries[section]));
        position = boundaries[section++];
      }
      sections[section].push(source.slice(position, script.start));
      blocks.push(source.slice(script.start, script.end));
      sections[section].push('<template data-yago-preserved-script="' + token + ":" +
        index + '"></template>');
      position = script.end;
    }
    while (section < boundaries.length) {
      sections[section].push(source.slice(position, boundaries[section]));
      position = boundaries[section++];
    }
    return {
      prefix: hasBody ? sections[0].join("") : "",
      body: hasBody ? sections[1].join("") : sections[0].join(""),
      suffix: hasBody ? sections[2].join("") : "",
      blocks: blocks,
      token: token
    };
  }

  function restore(components, preservation) {
    var document = preservation.prefix + components + preservation.suffix;
    var suffixStart = preservation.prefix.length + components.length;
    var missingPosition = -1;
    var resultLength = 0;
    var result = [];
    var restored = [];
    var pattern = /<template(?=[\t\n\f\r />])/gi;
    var closing = /<\/template\s*>/gi;
    var attribute = /(?:^|\s)data-yago-preserved-script\s*=\s*(["'])([^"']*)\1/i;
    var match;
    var position = 0;
    while ((match = pattern.exec(document)) !== null) {
      var end = tagEnd(document, pattern.lastIndex);
      if (end < 0) {
        break;
      }
      var marker = attribute.exec(document.slice(pattern.lastIndex, end));
      pattern.lastIndex = end;
      if (!marker || marker[2].slice(0, preservation.token.length + 1) !== preservation.token + ":") {
        continue;
      }
      var rawIndex = marker[2].slice(preservation.token.length + 1);
      if (!/^\d+$/.test(rawIndex)) {
        continue;
      }
      closing.lastIndex = end;
      var close = closing.exec(document);
      if (!close) {
        break;
      }
      if (missingPosition < 0 && suffixStart >= position && suffixStart <= match.index) {
        missingPosition = resultLength + suffixStart - position;
      }
      var leading = document.slice(position, match.index);
      result.push(leading);
      resultLength += leading.length;
      var index = Number(rawIndex);
      if (Number.isInteger(index) && preservation.blocks[index] && !restored[index]) {
        restored[index] = true;
        result.push(preservation.blocks[index]);
        resultLength += preservation.blocks[index].length;
      }
      if (missingPosition < 0 && suffixStart > match.index && suffixStart < closing.lastIndex) {
        missingPosition = resultLength;
      }
      position = closing.lastIndex;
      pattern.lastIndex = position;
    }
    if (missingPosition < 0 && suffixStart >= position) {
      missingPosition = resultLength + suffixStart - position;
    }
    result.push(document.slice(position));
    var missing = [];
    for (var index = 0; index < preservation.blocks.length; index++) {
      if (!restored[index]) {
        missing.push(preservation.blocks[index]);
      }
    }
    var html = result.join("");
    if (missing.length) {
      html = html.slice(0, missingPosition) + missing.join("") + html.slice(missingPosition);
    }
    return html;
  }

  window.yagoPortalScriptPreservation = { preserve: preserve, restore: restore };
})();
