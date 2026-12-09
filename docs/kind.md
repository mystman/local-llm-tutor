# Kind cluster (optional)

![The Kind cluster: what runs where, and what waits for what](kind-cluster.svg)

Everything except Ollama can also run in a local [Kind](https://kind.sigs.k8s.io) cluster on Podman: PostgreSQL, two Jobs that load School A and School B, [Dex](https://dexidp.io) for sign-in, the tutor with `-store pg`, and `otel-lgtm`, an OpenTelemetry backend with Grafana for the tutor's traces and token counts. In the cluster only signed-in users can ask, and the tenant comes from the sign-in. The image is built locally and copied into the cluster, so no registry is needed. `make kind-deploy` applies all of `deploy/` in one go, and everything starts at once, as the diagram shows. Nothing from the [PostgreSQL store](postgres.md) is needed: the first deploy makes the database passwords and the two users' passwords at random and keeps them only in the cluster, in the Secrets `tutor-db` and `tutor-dex`.

```sh
make kind-deploy     # the cluster when missing, the image, then deploy/ in one apply; safe to run again
make kind-forward    # the port-forwards to the tutor (8081), Dex (5556) and Grafana (3000) in one terminal; Ctrl-C stops all three
kubectl --context kind-tutor -n tutor get secret tutor-dex -o jsonpath='{.data.ALICE_PASSWORD}' | base64 -d; echo
make kind-down       # deletes the cluster with its data and passwords
```

`make kind-up` and `make kind-image` run the first two steps alone: the cluster, and the image built and loaded. A port-forward holds on to one pod: when a deploy replaces the tutor, Dex or `otel-lgtm` pod, requests through it fail for a few seconds (about 3 s in a test, 2026-12-08) while `make kind-forward` starts that port-forward again; after that they go to the new pod.

Then open `http://localhost:8081/` and sign in as `alice@school-a.example` (School A) or `bob@school-b.example` (School B, password in `BOB_PASSWORD`). Use `localhost`, not `127.0.0.1`: Dex sends the browser back to `http://localhost:8081/` only. The `curl` examples in the README and in [postgres.md](postgres.md) do not work in the cluster, because they carry no token.

Grafana on `http://localhost:3000/` shows the tutor's dashboard and traces; see [observability.md](observability.md).

- Ollama stays on the Mac. Pods reach it through the Service `ollama` (type ExternalName), which points to `host.containers.internal`; Podman's network proxy forwards that address to the Mac's 127.0.0.1. Clients use the full name `ollama.tutor.svc.cluster.local`: Ollama listening on 127.0.0.1 accepts only local-looking Host headers, and the short name `ollama` got 403 (Ollama 0.40.21, 2026-12-07).
- Kubernetes has no "start after" setting. The load Jobs and the tutor each have an init container that waits until PostgreSQL accepts TCP connections, which it does only after the schema files ran. On a first deploy the tutor can be ready before the Jobs finish, and until then it refuses every question; `make kind-deploy` reports done only after the Jobs.
- PostgreSQL is a StatefulSet with a 1 GiB volume. The schema files in `db/` run on its first start; after a schema change, delete the volume claim or the cluster.
- Each load Job fetches the book at the pinned commit with git, embeds it through Ollama and writes as `tutor_owner`. The Jobs run again on every deploy and give the same counts as the local loader: 361 chunks for School A, 38 for School B. The script deletes the finished Jobs before each apply, because a Job's pod template cannot change and a new image tag changes it.
- The tutor runs as one replica, because jobs live in its memory. Liveness checks `/healthz`, readiness `/readyz`; neither checks Ollama or Dex. With PostgreSQL stopped, the tutor left the Service after about 15 seconds and came back when the database did, without a restart (2026-12-07).
- The manifests are in `deploy/`, with `kustomization.yaml` listing them. The addresses are in `deploy/config.env` and Dex's config in `deploy/dex-config.yaml`. Kustomize makes a ConfigMap of each with a hash of the content in its name and writes that name into the pods, so a change starts those pods again on the next deploy. The ConfigMaps from `db/`, `corpus/files.txt` and the commit in `scripts/fetch-corpus.sh` are made by the script, because kustomize reads files only inside `deploy/`. Later deploys keep both Secrets, because the database was created with its passwords.
- The image tag is `dev-` and the start of the image ID. An unchanged image keeps its tag, so a deploy without code changes starts no pod again; after a code change the tutor gets a new pod. The script applies a small overlay in `.cache/kind/` that sets the tag; `deploy/` alone names `:dev`. Old images stay in the node until the cluster is deleted.
- Sign-in: the web form signs in at Dex with the authorization code flow and PKCE, keeps the token only in the page, and sends it to `/jobs` as `Authorization: Bearer`. The tutor checks the token's signature against Dex's keys, its issuer (`http://localhost:5556/dex`, the address the browser uses), its audience (`tutor-web`, the form's client) and its expiry; it fetches the keys inside the cluster. The tenant is the user's one group in the token. The two users are made up and listed in `deploy/dex-config.yaml`. Dex keeps its keys in memory, so after a Dex restart earlier sign-ins no longer pass and the form asks to sign in again.
