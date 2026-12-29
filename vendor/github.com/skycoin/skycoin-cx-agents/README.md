# skycoin-cx-agents

New here? [cx-agent-and-web-gui-guide.txt](cx-agent-and-web-gui-guide.txt)
shows step by step how to build the agents, start the agent-server web
GUI and do a first run of cx-agent for free.

[Native vision workflows](native-workflow-main-go/README.md) shows how to use
cx-agent with an OpenAI-compatible vision model, fresh role sandboxes, and a
host-owned build/screenshot loop, without the web GUI. It includes a runnable
Go launcher and guidance for calibrating a model that judges its own work.

cx-agent, the primary agent, a coding agent of our own written in CX in
t0-cx-agent-cx. agent-server and its web GUI run it by default. Beside it are
CX ports of two micro agents written in C for microcontrollers, kept as
reference agents, and the tests, tools, a coding benchmark and a terminal UI
of all three.

- femtoclaw, a port of manjunathshiva/femtoclaw
- zclaw, a port of tnm/zclaw

Each port is self-contained: its folder holds every file it runs, and no
folder is shared between agents, even where two ports hold identical files
(the t0-text and t0-date modules). Each port behaves byte for
byte like its C original. The tests run the C and the CX side by side and
compare every model request and every output.
The agents never hold an API key. They send Anthropic format requests to
backendstore, which holds the key and talks to the provider.

[agent-execution-modes-guide.txt](agent-execution-modes-guide.txt) says
where the agents run: host (Go and cx on a computer, or in a skywire visor)
or browser (wasm in a page), why the web GUI is wasm, and how to pick.

[microagents-guide.txt](microagents-guide.txt) says how to install, set up
and run them. [microagents-cx.tools/README.md](microagents-cx.tools/README.md)
is the full reference.

## Quick start

Needs Go 1.27.4 or newer, make, a C compiler and libcjson. `make test-wasm`
also needs Node, and `make server` and `make webgui` need TinyGo.

```
git clone https://github.com/skycoin/skycoin-cx-agents
cd skycoin-cx-agents
make cx tools     # cx at the version go.mod pins, backendstore, codingbench
make test         # every agent test on native cx
make test-wasm    # the same on cx.wasm under Node
make test-tui     # each agent through the TUI
```

`make help` lists every target. `CX=/path/to/cx` or
`SKYCOIN_CX_DIR=/path/to/skycoin-cx` tests another cx.

The web GUI is committed built, as `agentserver-go/webgui/agent-server.wasm.gz`
with TinyGo's `wasm_exec.js`, so `go build` and `go install` need no TinyGo.
After a change to the GUI, `make webgui` builds it again with the TinyGo
release that CI installs, and CI checks that the committed file matches.

## Layout

Every folder sits at the root and holds only files, named `NAME-LANGUAGE`,
with `.test` for its tests and `.tools` for what builds and runs them. Each
CX agent folder carries its tier, such as `t0-cx-agent-cx`, and names its
files `N<system><file>-<system>-<object>` in import order, see
[cx-agent](#cx-agent). Its `FILES.txt` says in one sentence what each file
holds.

```
femtoclaw-c/ t0-femtoclaw-cx/ t0-femtoclaw-cx.app/ t0-femtoclaw-cx.test/ t0-femtoclaw-cx.tools/ t0-cx-tools-femtoclaw/
zclaw-c/     t0-zclaw-cx/     t0-zclaw-cx.app/     t0-zclaw-cx.test/     t0-zclaw-cx.tools/     t0-cx-tools-zclaw/
microagents-cx.test/     provider and memoizing tests
microagents-cx.tools/    run-tests.sh, the CX test runner, backendstore and codingbench (Go)
codingbench-cx/          the coding benchmark tasks
codingbench-cx.test/     scripted stub runs, replayed by the tests
codingbench-cx.results/  live model runs, outside the Go module download
imagebench-cx/           the image tasks (codingbench -task-set imagebench-cx)
imagebench-cx.tools/     draws the test images of the image tasks
agenttrace-go/           the NDJSON trace of a run and its line diff (Go)
modelstub-go/            the deterministic stub model of backendstore stub (Go)
t0-cx-agent-cx/ t0-cx-agent-cx.test/ t0-cx-tools-cxagent/
cxprogramhost-go/        runs a cx program in the calling process and answers its run client calls, for deskrunner and the skywire visor (Go)
t1-cx-tools-deskrunner/  runs cx-agent in one js/wasm process, for the skywire wasm visor desk and the CX desktops, whose windows and files its desktop tool controls (Go)
t0-cxtui-cx/ t0-cxtui-cx.*/    the terminal UI that drives an agent
t0-tetris-cx/ t0-tetris-cx.*/  the layered plugin test (#79): a Tetris in layered modules, checked
                                byte for byte against termanim tetris
                                and played on the terminal with tcell, through cx-tetris,
                                cx with github.com/skycoin/cx-tcell and the sound of
                                github.com/skycoin/cx-sound (t0-cx-tools-cxtetris)
t0-tetrismatch-cx/ cxtetrismatch-go/  a two player match of that Tetris over a port, and
                                the Go package that runs it in the calling process,
                                for the skywire visor
modelbackend-go/         provider forwarding, translations, store key and prices (Go)
agentserver-go/          the agent server: HTTP API, runs, keys, sandboxes, history, for the command and the skywire visor (Go)
agent-server-main-go/    the agent-server command
agent-server-cli-main-go/ its CLI, every operation one API call
agent-server-api-go/     the API types, error codes, routes and Go client
agent-server-webgui-main-go/ the web GUI on the same API, built with TinyGo
jsoncodec-go/            reads and writes JSON without reflection, for the GUI under TinyGo (Go)
jsoncodec-gen-main-go/   writes the JSONRead and JSONWrite methods of a package from its json tags
```

FileLog, the redo and undo journal of file system operations, lives in the
skycoin-cx module `github.com/skycoin/skycoin-cx/t0-cx-library-driver`, in the
packages `t0-cx-library-filelogdriver`, `t1-cx-library-filelogre` and
`t2-cx-library-filelogun`.

[agent-server-main-go/README.md](agent-server-main-go/README.md) says how to run
agents in sandboxes with the server, its CLI and its GUI.

The `.app` folders hold the overrides the app hosts use (the Android app in
skycoin/skycoin-cx-playground-android).

The Go module is `github.com/skycoin/skycoin-cx-agents`. A front end that
needs the agent folders can require it and find them with
`go list -m -f '{{.Dir}}' github.com/skycoin/skycoin-cx-agents`.

This history was split out of skycoin/skycoin-cx-playground-android.
References such as `(skycoin/skycoin-cx-playground-android#62)` in commit
messages point at pull requests there.

## cx-agent

cx-agent is a coding agent of our own in CX. It uses the three ports as a
reference but not as a model for its structure. It takes the arguments of
femtoclaw (`++task`, `++host-calls=live|record|replay`, `++recording-file`, `++model-backend-url`,
`++host-client-command`, `++code-tools-enabled`, `++code-tool-command`, `++transcript-file`, `++round-timings-file`,
`++replay-file-writes`) and writes the same tape, so codingbench, the record and replay
scripts and the TUI run it unchanged. Its tools are `get_current_time`,
`read_file`, `write_file`, `edit_file`, `list_dir`, and `run_cx` and `check`
with `++code-tools-enabled`.

```
cx --enable=file,net,osproc,clock t0-cx-agent-cx ++task="Write /spiffs/hello.cx" ++model-backend-url=http://127.0.0.1:18080 ++host-client-command=build/microagents/backendstore
codingbench -mode record -scripted -run NAME -agents cx-agent ...
sh t0-cxtui-cx.tools/run.sh cx-agent
```

One `AgentState` holds all of the agent's state in RAM; no state lives
outside it. Three parts work on it:

- The tick systems decide what the agent does next, by the phase of the
  live `AgentChatTurn`.
- The recording, `AgentHostCallRecording`, holds every host call and its
  result. Record mode appends to it and replay mode answers from it and
  stops at the first difference.
- The load and finish stages, `agentRunStageLoad` and
  `agentRunStageFinish`, are the only code that loads or saves state: the
  recording, the inbound file, the `++clock-override-file` values, the
  round timings and the transcript. The run saves once, at its end.

A whole file is read or written only by `agentFileSystemFileContentRead`
and `agentFileSystemFileContentWrite`, and the finish stage streams the
recording a line at a time. A host call is any operation on the world outside the agent: the
clock, a file, a listing, the next inbound message, a model request or a
code tool. `AgentHostCallMode` chooses whether each is made live, made and
recorded, or replayed from the recording, and `AgentHostCallKind` names the kind
of host call on each line of the recording.

Every object the agent keeps is allocated in a manager that `AgentState`
owns, and is named by a Gid, never by a pointer or an index held at rest.
Each kind has three types: `<Object>Def` holds the object, `<Object>Gid`
names one (type tag, generation and slot in one i64) and `<Object>Mgn` is
the fixed array that allocates and releases them. CX has no generics, so
`go run ./t0-cx-tools-cxagent` writes the Gid and Mgn files from one table
and its test fails when one is stale. A manager gets only the operations
the agent calls, each named for its object, such as `AgentChatTurnGet`,
`AgentChatTurnAllocate`, `AgentChatTurnRelease`, `AgentChatTurnMgnInitialize`,
`AgentLlmHttpCallTimingGidCompose`, `AgentLlmHttpCallTimingMgnCountRead`
and `AgentLlmHttpCallTimingMgnFullRead`, and a second test fails when the
table lists one that nothing calls. `main` runs the init stage,
`agentRunStageInit`, first, which empties every manager.

| Object | Capacity | What it is |
|---|---|---|
| `AgentChatUserRequest` | 64 | a request a person sent to the agent |
| `AgentChatTurn` | 1 | the turn answering one request |
| `AgentLlmConversationEntry` | 1024 | one entry of the conversation, with the tool calls it names |
| `AgentBuiltinToolDefinition` | 8 | a built-in tool as the model sees it, append-only |
| `AgentBuiltinToolCall` | 2048 | a tool call, arguments decoded once |
| `AgentLlmRequest` | 1 | one HTTP call to the LLM on its way out |
| `AgentLlmReply` | 1 | the reply of that call |
| `AgentLlmHttpCallTiming` | 1024 | the times of one call, append-only |
| `AgentHostCallRecordingLine` | 4096 | one line of the recording, append-only |
| `AgentClockOverride` | 256 | a stand-in time of `++clock-override-file`, append-only |
| `AgentChatReply` | 64 | a reply of the agent |

The conversation only grows. Each LLM request begins with the bytes of the one
before it, up to the closing `]}`, the one place where the format does not allow
it. A failed turn stays, and an assistant entry after it says that it failed. A
turn starts only when 42 entries and 320 tool calls are free, the most one turn
can need. Otherwise the person gets the reply that the conversation is full, and
nothing is removed. The user request `/new` starts a new conversation, on the
terminal and in an inbound file. The agent server starts a process for each
message, so there each message, and each New chat, has its own conversation.

On a 64 bit host the arrays of entries and tool calls take 369,664 bytes without
their texts, and took 34,624 with the earlier capacities of 64 and 256. A
recording holds each request whole and is written when the run ends, so
recording a long conversation needs a larger `--heap-max`.

The first line of a recording names its format, now 4. A recording without the
line has format 1, and its replay drops a full conversation and a failed turn as
the agent of that time did.

A failed turn is a turn that ends without an answer of the LLM. cx-agent sends
the same request again when that can help. It repeats only the request to the
LLM, never a tool, and a repeat is not counted in the 20 requests of a turn.

| Cause | Repeats | Wait before each repeat |
|---|---|---|
| no connection, no answer in 5 minutes, status 429, 500, 502, 503, 504 or 529 | 3 | 2, 10 and 30 seconds, or `Retry-After` up to 60 seconds |
| broken JSON, no text, more than 16 tool calls | 1 | none |
| any other status, a conversation that is too long for the LLM | 0 | |

The person then reads the cause and what to do. The text of the server is shown
only for status 400, on one line of at most 200 bytes and without words long
enough to be a key. After 20 requests without an answer the turn ends, the
results of the tools stay in the conversation, and `continue` goes on from there.

A text that ends at the output limit of the LLM (`max_tokens`) is shown with a
note that it is not complete. A tool call in such a reply may be cut, so none of
its calls runs. The LLM reads that as their result and can send them again.

From format 4 on the recording holds each attempt. `net-retry-after` holds the
seconds the server asked for, and `net-request-repeat` the number of the repeat
and its wait. A replay checks both and does not wait. A `net-reply` with status
0, 1 or 2 has no HTTP status, as the connection failed, the 5 minutes passed or
the request was not sent. The replay of an older recording ends the turn at the
first failure, as that run did.

The token counts that the LLM service reports are in the reply, in the terminal
after each round, and from format 3 on in the recording. `net-token-count` holds
the input that was not cached, the cached input read and written, and the output.
A count that the service leaves out reads `not reported`, so it differs from 0.
The whole request before is the unchanged beginning of the next one. When the
service reads fewer cached tokens than that, `net-prefix-cache-miss` records both
numbers. Some OpenAI models round the cached count down to a multiple of 128, so
they show small misses. The Anthropic API looks back 20 blocks for a cached
beginning, so a round with more blocks than that also misses.

`AgentChatUserRequestOrder`, `AgentLlmConversationEntryOrder` and
`AgentChatReplyOrder` keep the Gids of requests, entries and replies in
order, since a free list does not. `AgentHostCallRecording` reads and
writes the recording of the host calls.

The project folder `t0-cx-agent-cx` carries its tier, 0, as it uses no
other folder of the repository. Every file in it holds one function, one
type, the methods of one type, or one constant group, and is named
`N<system><file>-<system>-<object>-<what>.cx` in import order, such as
`N01013-agent-llm-conversation-entry-def.cx`. A system is the common name
prefix of its files and has its own hundred, so `N010` is `agent-llm` and
`N01013` its 13th file. The last words say what the file holds, its
operation or content, and portlayout rejects a name with a word that says
nothing, such as operations, values, update, helpers, common, misc, types
or a name that ends in state. A str
that carries meaning is held in a one-field struct named for what it
holds, such as `AgentChatUserRequestText` or
`AgentFileSystemPathSandboxText`, as CX takes no `type X str`. Only the
module functions work on plain str.

Nouns and verbs never share a file (#27). A noun file declares a type,
constants or a variable and no function, such as a Def, a Gid or a Mgn.
The methods of a type are its object operations, in a file named for the
operations it holds, such as
`N01106-agent-chat-turn-initialize-allocate-get-release.cx`, after the
nouns of its hundred. The tick systems are the system operations, each in
a file named for what it does, such as `N01703-agent-llm-reply-parse.cx`,
and the stages and `main` the project operations. portlayout checks all
of it.

Code that would call deeper lives in module folders nested in
`t0-cx-agent-cx`, each its own cx package at a lower tier and named the
same way: `t0-text` (package `texts`, with a text system of str helpers
and a json system of the JSON string quote and decode) and `t0-run-abort`
(`run.Abort`, which prints FATAL and exits). A module is a library: it
declares its own `State`, which the agent holds and hands in as the first
argument of the operations that use it, and has no main, no system and no
global. A library imports no module of the repository, only the sys
packages of cx, and only the agent imports libraries. The recording field
escape is the tape format of the agent, so it is `FieldEscape` and
`FieldUnescape` of `AgentHostCallRecording`. Inside one
module a call chain is at most three levels: `main`, then a stage or a
system, then a manager or object function, which calls nothing else in
the module. Flat code in a system is preferred over a helper, and a
function with one short use is written in place.

`main` in `N02101-agent-main.cx` runs the five stages itself: init, setup
and load (`agentRunStageInit`, `agentRunStageSetup`, `agentRunStageLoad`),
execute, one single threaded tick loop like a game loop until the requests
run out, and finish (`agentRunStageFinish`). Each tick calls eight systems
in order, free update functions that hold no data: take a user request,
build the LLM request, make the HTTP call, parse the reply, wait before a
repeat of the request, run the tool calls, end the turn, print the
replies. Each acts only on a turn in its own
phase. There is no recursion, no callback and no interface; tools are
dispatched on an integer kind.

JSON exists only at the HTTP boundary. The request is the typed
`AgentLlmRequest` until `agentLlmHttpCallSystemUpdate` encodes it once, and
the raw reply body is decoded once by `agentLlmReplyParseSystemUpdate` into
the typed `AgentLlmReply` and its tool calls, in one pass. The assistant's
content blocks and a tool call's input go back out as the bytes the LLM sent.

`t0-cx-agent-cx.test` holds the part tests and a recorded tape that the runner
replays twice, on the old loop and on vm, and once changed by a byte.
`t0-cx-tools-cxagent/steps-compare.sh RUN` prints the operations cx-agent and
femtoclaw run to replay each task of a scripted stub run, from a cx built with
`make cx-opcount`.

## License

skycoin-cx-agents is licensed under the
[GNU Affero General Public License v3.0](LICENSE) (AGPL-3.0-only). A commercial
license is also available for uses that cannot comply with the AGPL. See
[COMMERCIAL-LICENSE.md](COMMERCIAL-LICENSE.md). The code from femtoclaw and zclaw
keeps its MIT license, see [THIRD-PARTY-LICENSES.md](THIRD-PARTY-LICENSES.md).
