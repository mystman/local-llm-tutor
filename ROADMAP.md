# Roadmap

Planned extensions, in the order they are meant to be done.

## 1. pgvector instead of the in-memory index

Store the chunks and their embeddings in PostgreSQL with the pgvector extension, and search with a SQL query instead of comparing the question with every chunk in Go.

Two made-up tenants share the table and are kept apart by PostgreSQL row-level security: the search query has no tenant filter of its own, and the database still returns only the asking tenant's chunks.

- Shows: the same eval on a different store, so the retrieval results can be compared directly. At 363 chunks no speed gain is expected; this is not measured yet.
- Shows also: why the service connects with a role that neither owns the table nor bypasses row-level security, why the tenant is set per transaction when connections are pooled, and what happens to filtering once an approximate (HNSW) index is added.
- Needs: a PostgreSQL server with pgvector (Homebrew or a container). The `-min-score` threshold can stay as it is: the embeddings have length 1, so pgvector's inner product operator gives the same score, only with its sign flipped.
- Check before starting: how the row-level security policy behaves when no tenant is set, and how the tenant is passed to the database as a query parameter.

## 2. Long calls as jobs

`POST /ask` would return a job ID at once, and the answer would be fetched later with a second request.

- Shows: how to handle calls that take longer than a request should. In the eval, the median answer took 14 to 20 seconds depending on the run, and the slowest took 94 seconds, longer than the 60 second default timeout.
- Needs: nothing outside Go. Open questions: where job state lives, how long it is kept, and what happens to jobs when the service restarts.

## 3. A simple web form

One HTML page served by the service, so a question can be tried from a browser without `curl`. It would use the job endpoint from item 2 and show that the answer is on its way.

- Shows: the service used the way a person would use it, with the waiting time visible.
- Needs: no framework, one static page with a few lines of script.

## 4. Kind cluster

Run the service in a local Kind cluster, with Ollama still running on the host.

- Shows: packaging the service (image, Deployment, Service, probes) and how a pod reaches a model server outside the cluster.
- Open question: how a pod reaches Ollama on the host on this machine. To be checked before starting.

## 5. Keycloak sign-in

Put the service behind a Keycloak sign-in, so only signed-in users can ask questions.

- Shows: token checks in front of an API, and what the service needs to know about the user.
- Needs: a Keycloak instance, most naturally inside the cluster from item 4.

## Not planned

A hosted model behind the same interface. It would send questions and passages to an outside service, and the project is meant to run entirely on one machine.
