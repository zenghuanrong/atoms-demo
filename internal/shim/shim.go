package shim

import (
	"fmt"
	"strings"
)

const previewCSP = `default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data:; connect-src 'none'; font-src 'none'; base-uri 'none'; form-action 'none'`
const publishedCSP = `default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data:; connect-src 'self'; font-src 'none'; base-uri 'none'; form-action 'none'`

const previewSDK = `<script>
(function () {
  var PROJECT = "__PROJECT__";
  var seq = 0, pending = {};
  function call(op, payload) {
    return new Promise(function (resolve, reject) {
      var id = ++seq;
      pending[id] = { resolve: resolve, reject: reject };
      parent.postMessage({ source: "atom-app", id: id, op: op, payload: payload, projectId: PROJECT }, "*");
    });
  }
  window.addEventListener("message", function (event) {
    if (event.source !== parent) return;
    var msg = event.data || {};
    if (msg.source !== "atoms-host" || !msg.id || !pending[msg.id]) return;
    var p = pending[msg.id];
    delete pending[msg.id];
    if (msg.ok) p.resolve(msg.data);
    else p.reject(new Error(msg.error || "数据桥请求失败"));
  });
  window.atomData = {
    list: function (collection) { return call("list", { collection: collection }); },
    create: function (collection, record) { return call("create", { collection: collection, record: record }); },
    update: function (collection, id, patch) { return call("update", { collection: collection, id: id, patch: patch }); },
    remove: function (collection, id) { return call("remove", { collection: collection, id: id }); }
  };
  window.atoms = {
    tools: {
      call: function (name, args) { return call("tool", { name: name, args: args || {} }); },
      list: function () { return call("tools", {}); }
    }
  };
})();
</script>`

const publishedSDK = `<script>
(function () {
  var SLUG = "__SLUG__";
  function request(op, payload) {
    var body = Object.assign({ op: op }, payload || {});
    return fetch("/api/apps/" + SLUG + "/records", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body)
    }).then(function (response) {
      return response.json().then(function (data) {
        if (!response.ok || !data.ok) throw new Error(data.error || "数据请求失败");
        return data.data;
      });
    });
  }
  window.atomData = {
    list: function (collection) { return request("list", { collection: collection }); },
    create: function (collection, record) { return request("create", { collection: collection, record: record }); },
    update: function (collection, id, patch) { return request("update", { collection: collection, id: id, patch: patch }); },
    remove: function (collection, id) { return request("remove", { collection: collection, id: id }); }
  };
  function tool(name, args) {
    return fetch("/api/apps/" + SLUG + "/tools", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ name: name, args: args || {} })
    }).then(function (response) {
      return response.json().then(function (data) {
        if (!response.ok || !data.ok) throw new Error(data.error || "工具调用失败");
        return data.data;
      });
    });
  }
  window.atoms = {
    tools: {
      call: tool,
      list: function () {
        return fetch("/api/tools").then(function (r) { return r.json(); }).then(function (d) { return d.tools; });
      }
    }
  };
})();
</script>`

func injectHead(html, csp string) string {
	meta := `<meta name="viewport" content="width=device-width, initial-scale=1" />` + "\n" +
		`<meta http-equiv="Content-Security-Policy" content="` + csp + `" />`
	if strings.Contains(strings.ToLower(html), `name="viewport"`) {
		meta = `<meta http-equiv="Content-Security-Policy" content="` + csp + `" />`
	}
	if i := strings.Index(strings.ToLower(html), "<head"); i >= 0 {
		if end := strings.Index(html[i:], ">"); end >= 0 {
			pos := i + end + 1
			return html[:pos] + "\n" + meta + html[pos:]
		}
	}
	return "<head>\n" + meta + "\n</head>\n" + html
}

func injectBeforeHeadEnd(html, snippet string) string {
	lower := strings.ToLower(html)
	if i := strings.LastIndex(lower, "</head>"); i >= 0 {
		return html[:i] + "\n" + snippet + "\n" + html[i:]
	}
	if i := strings.Index(lower, "<body"); i >= 0 {
		if end := strings.Index(html[i:], ">"); end >= 0 {
			pos := i + end + 1
			return html[:pos] + "\n" + snippet + html[pos:]
		}
	}
	return snippet + "\n" + html
}

func Preview(html, projectID string) string {
	safe := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(projectID)
	output := injectHead(html, previewCSP)
	return injectBeforeHeadEnd(output, strings.ReplaceAll(previewSDK, "__PROJECT__", safe))
}

func Published(html, slug string) string {
	safe := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(slug)
	output := injectHead(html, publishedCSP)
	return injectBeforeHeadEnd(output, strings.ReplaceAll(publishedSDK, "__SLUG__", safe))
}

func CSPHeader(published bool) string {
	if published {
		return publishedCSP
	}
	return previewCSP
}

func Debug(html string) string {
	return fmt.Sprintf("%d chars", len(html))
}
