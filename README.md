# Two-agent A2A experiment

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
    "files": ["cmd/agent/load.go", "cmd/agent/config.go", "go.mod"],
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
