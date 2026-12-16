# An llm cluster with coordinator and workers

## Architecture

```mermaid
flowchart LR
    Client["Codex or another MCP client"]

    subgraph Mac["Mac"]
        Coordinator["Coordinator · 127.0.0.1:8080"]
        MacWorker["A2A worker · 127.0.0.1:8081"]
        MacModel["Ollama · GPT-OSS 20B"]
    end

    subgraph Linux["Linux PC · 192.168.10.61"]
        LinuxWorker["A2A worker · port 8081"]
        LinuxModel["Ollama · GPT-OSS 20B"]
    end

    Client -->|"MCP /mcp · submit_code_review"| Coordinator
    Client <-->|"MCP · poll status and fetch report"| Coordinator
    Coordinator -->|"A2A · file bundle 1"| MacWorker
    Coordinator -->|"A2A · file bundle 2"| LinuxWorker
    MacWorker <-->|"Review files"| MacModel
    LinuxWorker <-->|"Review files"| LinuxModel
    MacWorker -->|"A2A · findings"| Coordinator
    LinuxWorker -->|"A2A · findings"| Coordinator
    Coordinator <-->|"Synthesize one report from both findings"| MacModel
```

With two or more files and two configured workers, one MCP review job sends two
file bundles in parallel. Each worker receives its assigned source inline.
The coordinator waits for both findings and uses the original source to
synthesize one report.

## Repository layout

| Directory | Responsibility |
| --- | --- |
| `cmd/agent` | Starts a worker or coordinator from configuration |
| `cmd/coordinator` | CLI for submitting jobs to running agents |
| `internal/agent` | A2A server, task processing, routing, HTTP and MCP tools |
| `internal/backend` | Ollama and MCP model clients |
| `internal/dispatch` | CLI job dispatch and response handling |
| `internal/job` | Source bundles, Git revisions, and A2A delivery |
| `configs` | Example agent topology |

## Run the agents

Run the worker and coordinator in separate terminals using the shared [topology file](configs/topology.json).

```sh
go run ./cmd/agent -config configs/topology.json -id worker
```

```sh
go run ./cmd/agent -config configs/topology.json -id coordinator
```

The coordinator resolves its `workers` list to the named agents' A2A URLs. Each agent selects its own backend. The optional `code-review` agent resolves `mcp_server` through the `mcp_servers` map and expects the existing MCP server to be running separately. Start it with the same command using `-id code-review`.

For a LAN worker, set its `listen` to an address reachable on that machine and its `url` to the worker's LAN address as seen by the coordinator. Keep the worker's Ollama URL on loopback when Ollama runs on the same machine.

Send one prompt to the coordinator:

```sh
go run ./cmd/coordinator -timeout 3m <<'JSON'
{"subtasks":[{"worker":"coordinator","url":"http://127.0.0.1:8080/","prompt":"Describe how to implement a Go function that returns the first element in a slice. Include the edge case and keep the answer under 70 words."}]}
JSON
```

The coordinator sends an edge-case assignment to the worker over A2A and passes the worker's finding to local Ollama for synthesis. The CLI returns the final answer and coordinator task ID. The coordinator logs the delegated message and worker task IDs so you can match them against the worker log.


## Worker load

Each agent serves its in-flight A2A job count and process uptime in milliseconds (`uptime_ms`) at `/status`.

```sh
curl -fsS http://127.0.0.1:8081/status
```

Add additional agent definitions and list their IDs in the coordinator's `workers` array to enable least-load routing. The coordinator probes workers concurrently before each delegation, skips unavailable status endpoints, and rotates between equally loaded workers. A single worker still receives requests directly. The count includes work waiting on a configured MCP or Ollama backend, and covers only jobs running through that agent process.

## Send source files with a review request

Run the CLI on the machine that has the source. It reads only the named files under `root` and sends their bytes and relative paths as A2A file parts over the existing HTTP endpoint. The project manifest lists the selected paths and any supplied metadata. Add a `project_structure` metadata string if the worker needs a view beyond the selected paths. The receiving agent needs no Git checkout and creates no files.

```sh
go run ./cmd/coordinator -timeout 3m <<'JSON'
{
  "subtasks": [{
    "worker": "coordinator",
    "url": "http://127.0.0.1:8080/",
    "prompt": "Review worker selection and cite file paths.",
    "root": ".",
    "files": ["internal/agent/load.go", "internal/agent/config.go", "go.mod"],
    "metadata": {
      "project": "go-llm-cluster",
      "project_structure": "cmd/agent serves A2A; cmd/coordinator submits requests",
      "scope": "Routing and configuration correctness"
    }
  }]
}
JSON
```

To split a review manually, include one subtask per worker with its own URL and file list. The CLI submits those subtasks concurrently. When a request goes through the coordinator agent, it forwards the attachments to its selected worker and includes the source context in local synthesis.

Bundles accept up to 64 UTF-8 files and 128 KiB of rendered text including paths, metadata, and the prompt. Leave some room for the coordinator's delegation instructions. Both sending paths retry a dial failure once. A failure after a possible send is returned to the caller to avoid duplicate jobs. Rebuild the receiving agents before sending file parts.

## Submit a job over HTTP

A coordinator started with a configured worker exposes `POST /jobs`. Send a prompt, optional string metadata, and optional files as relative paths with inline UTF-8 content.

```sh
curl -fsS --max-time 180 http://127.0.0.1:8080/jobs \
  -H 'Content-Type: application/json' \
  --data-binary @- <<'JSON'
{
  "prompt": "Review this function for edge cases.",
  "metadata": {"project": "example", "project_structure": "src/first.go"},
  "files": [
    {"path": "src/first.go", "content": "package example\nfunc First(xs []int) int { return xs[0] }\n"}
  ]
}
JSON
```

Submission returns HTTP `202 Accepted` with a `job_id`. Poll these coordinator endpoints:

| Endpoint | Response |
| --- | --- |
| `GET /job-status/{job_id}` | The ID, `in_progress`, `completed`, or `failure`, and elapsed time in `runtime_ms` |
| `GET /result/{job_id}` | HTTP `202` while running, then HTTP `200` with the final A2A task or error. Read `result.status.message.parts` for the answer. |
| `GET /workers/status` | Each configured worker's ID, status URL, reachability, active job count, and `uptime_ms` (`null` if unavailable or unreported) |

The coordinator keeps the most recent 128 jobs in memory, evicts the oldest finished job when full, and accepts up to 16 concurrent HTTP submissions. Jobs run independently of the submitting HTTP connection, with the coordinator's configured timeout. Restarting the process clears this history. The server uses inline file contents. Existing A2A JSON-RPC and `GET /status` remain available.

### Choose a working tree or Git revision

For CLI submissions, set `source` on each subtask alongside `root` and `files`.

- `"source": {"type": "local"}` reads the named files from disk, including uncommitted changes. This is the default.
- `"source": {"type": "git", "ref": "HEAD"}` reads the named files from a commit in the local repository at `root`. Use a branch, tag, or commit SHA. Omitting `ref` selects `HEAD`.

The CLI resolves the revision once per subtask and includes its commit SHA in the bundle manifest. It reads only the named files and performs no checkout or fetch. Workers need neither Git nor access to the repository. HTTP `POST /jobs` continues to accept inline file contents.

## Connect an MCP client

The coordinator exposes a Streamable HTTP MCP endpoint at
`http://127.0.0.1:8080/mcp` with the example topology. Add that URL as a remote
HTTP MCP server in your client. The coordinator offers these tools:

| Tool | Arguments |
| --- | --- |
| `submit_code_review` | `prompt`, optional string `metadata`, and optional `files` with relative `path` and inline `content` |
| `get_job_status` | `job_id` returned by submission |
| `get_job_result` | `job_id`; inspect `result.status.message.parts` for the final review |

The tools share the same background job store and limits as `POST /jobs`.
Each submitted job delegates to one worker through the existing load-aware
routing. The endpoint is intended for the local coordinator binding in the
example topology.

### Register the coordinator in Codex

```sh
codex mcp add cluster-review --url http://127.0.0.1:8080/mcp
codex mcp get cluster-review
```

Open a new Codex session and ask it to use `cluster-review` to submit the files you want reviewed. The live smoke test used a direct Python MCP client against the registered URL. It sent `initialize`, `notifications/initialized`, and `tools/list` before calling the review tools.

### Reproduce the routing review with curl

Run this from the repository root. The command bundles the same three files as the live routing review and sends them inline to the coordinator.

```sh
python3 - <<'PY' | curl -fsS http://127.0.0.1:8080/mcp \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -H 'MCP-Protocol-Version: 2025-03-26' \
  --data-binary @-
import json
from pathlib import Path

paths = [
    "internal/agent/load.go",
    "internal/job/send.go",
    "internal/agent/delegate.go",
]
print(json.dumps({
    "jsonrpc": "2.0",
    "id": 11,
    "method": "tools/call",
    "params": {
        "name": "submit_code_review",
        "arguments": {
            "prompt": (
                "Review the attached Go files for load balancing, delivery and failure "
                "handling. Report only concrete defects supported by the supplied code. "
                "For each, cite the path and function, explain the impact and give a "
                "concise fix. Give at most two findings, or say no findings."
            ),
            "metadata": {"project": "go-llm-cluster", "scope": "routing"},
            "files": [
                {"path": path, "content": Path(path).read_text()}
                for path in paths
            ],
        },
    },
}))
PY
```

Copy the `job_id` from the MCP tool's `structuredContent`. Poll `get_job_status` with that ID, then call `get_job_result` once the status is `completed` or `failure`. The MCP and REST APIs share job IDs, so these equivalent REST calls also work:

```sh
job_id='REPLACE_WITH_JOB_ID'
curl -fsS "http://127.0.0.1:8080/job-status/$job_id"
curl -fsS "http://127.0.0.1:8080/result/$job_id"
```

### Verify review findings

The live test completed a routing review on the Mac worker and a file-bundling review on the Linux worker. A third review reached the coordinator's four-minute deadline after its worker finished. I compared the completed findings with the source, `go.mod`, and the existing tests. The loop-variable capture claim did not apply to the project's Go version, and the path-traversal claim conflicted with the existing path validation and its test. Treat the model output as review leads and run `go test ./...` and `go vet ./...` separately when validating the code.

### Review files on two workers in one MCP job

Use a coordinator topology with `"workers": ["worker", "pc-worker"]`. In the
example, `worker` points to the Mac at `127.0.0.1:8081` and `pc-worker`
points to Linux at `192.168.10.61:8081`. Rebuild and restart the coordinator,
and make sure both workers are running versions that accept inline files.

```sh
go build -o ./agent ./cmd/agent
./agent -config configs/topology.json -id coordinator
```

With two or more files, `submit_code_review` sends alternating files to the
first two configured workers in parallel. Each gets the review instructions,
metadata, the list of included paths, and its own file contents. The
coordinator uses both findings and the original source to produce one report.
If either worker fails, the job reports a failure naming the worker.
Submissions with one file or one configured worker use the single-worker path.

From another terminal at the repo root, submit and poll **one** MCP job:

```sh
curl -fsS http://127.0.0.1:8080/workers/status
python3 - <<'PY'
import json
import os
from pathlib import Path
import time
import urllib.request

endpoint = os.environ.get("CLUSTER_MCP_URL", "http://127.0.0.1:8080/mcp")

def call(tool, arguments):
    body = json.dumps({
        "jsonrpc": "2.0", "id": 1, "method": "tools/call",
        "params": {"name": tool, "arguments": arguments},
    }).encode()
    request = urllib.request.Request(endpoint, data=body, headers={
        "Content-Type": "application/json",
        "Accept": "application/json, text/event-stream",
        "MCP-Protocol-Version": "2025-03-26",
    })
    with urllib.request.urlopen(request, timeout=15) as response:
        raw = response.read().decode()
        if response.headers.get_content_type() == "text/event-stream":
            raw = next(line[5:] for line in raw.splitlines() if line.startswith("data:"))
        reply = json.loads(raw)
    if "error" in reply or reply["result"].get("isError"):
        raise RuntimeError(reply)
    return reply["result"]["structuredContent"]

files = ["internal/job/send.go", "internal/job/git.go"]
accepted = call("submit_code_review", {
    "prompt": "Review for concrete correctness issues. Give at most one finding per file with evidence, or say no findings.",
    "metadata": {"project": "go-llm-cluster", "go_version": "1.27"},
    "files": [{"path": p, "content": Path(p).read_text()} for p in files],
})
job = {"job_id": accepted["job_id"]}
print(job["job_id"], flush=True)
deadline = time.monotonic() + 300
while call("get_job_status", job)["status"] == "in_progress":
    if time.monotonic() >= deadline:
        raise TimeoutError(job["job_id"])
    time.sleep(2)

result = call("get_job_result", job)
print(json.dumps(result, indent=2))
if result["status"] != "completed":
    raise SystemExit(1)
PY
```

The coordinator log records both worker names and delegated A2A task IDs.
