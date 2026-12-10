const PREVIEW_CSP =
  "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data:; connect-src 'none'; font-src 'none'; base-uri 'none'; form-action 'none'";

const SDK = (projectId: string) => `<script>
(function () {
  var PROJECT = ${JSON.stringify(projectId)};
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
</script>`;

export function injectPreview(html: string, projectId: string): string {
  let output = html;
  const meta = `<meta http-equiv="Content-Security-Policy" content="${PREVIEW_CSP}" />`;
  if (/name=["']viewport["']/i.test(output)) {
    output = output.replace(/<head[^>]*>/i, (m) => `${m}\n${meta}`);
  } else {
    output = output.replace(
      /<head[^>]*>/i,
      (m) => `${m}\n<meta name="viewport" content="width=device-width, initial-scale=1" />\n${meta}`,
    );
  }
  const sdk = SDK(projectId);
  if (/<\/head>/i.test(output)) {
    output = output.replace(/<\/head>/i, `${sdk}\n</head>`);
  } else if (/<body[^>]*>/i.test(output)) {
    output = output.replace(/<body[^>]*>/i, (m) => `${m}\n${sdk}`);
  } else {
    output = sdk + output;
  }
  return output;
}
