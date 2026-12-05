// loader.js starts the Go wasm GUI, agent-server.wasm, with wasm_exec.js.
(function () {
  const loading = document.getElementById("loading");
  if (typeof Go === "undefined") {
    loading.textContent = "The GUI could not load wasm_exec.js. Run make webgui in skycoin-cx-agents.";
    return;
  }
  const go = new Go();
  WebAssembly.instantiateStreaming(fetch("agent-server.wasm"), go.importObject).then((result) => {
    go.run(result.instance);
  }).catch((err) => {
    loading.textContent = "The GUI could not load: " + err;
  });
})();
