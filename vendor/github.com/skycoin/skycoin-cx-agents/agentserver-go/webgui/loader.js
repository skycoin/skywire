// loader.js starts the Go wasm GUI, agent-server.wasm, with wasm_exec.js.
(function () {
  const loading = document.getElementById("loading");
  if (typeof Go === "undefined") {
    loading.textContent = "The GUI could not load wasm_exec.js. Run make webgui in skycoin-cx-agents.";
    return;
  }
  const go = new Go();
  fetch("agent-server.wasm").then((response) => {
    if (response.status === 404) {
      throw new Error("this server was built without its web GUI. The API and agent-server-cli work. For the GUI, run make server in skycoin-cx-agents, which needs TinyGo.");
    }
    return WebAssembly.instantiateStreaming(response, go.importObject);
  }).then((result) => {
    go.run(result.instance);
  }).catch((err) => {
    loading.textContent = "The GUI could not load: " + err.message;
  });
})();
