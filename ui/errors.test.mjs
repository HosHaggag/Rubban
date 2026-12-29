import test from 'node:test';
import assert from 'node:assert/strict';
import { explainError, clusterDown, couldNotRead } from './errors.js';

test('raw network and API errors become plain words', () => {
  const refused = explainError(new Error('Kubernetes discovery unavailable: Core discovery: dial tcp 127.0.0.1:46999: connect: connection refused'), { context: 'dev' });
  assert.equal(refused.kind, 'unreachable'); assert.match(refused.text, /127\.0\.0\.1:46999/); assert.ok(clusterDown(refused));
  assert.equal(explainError(Object.assign(new Error('pods is forbidden: User "x" cannot list'), { status: 403 })).kind, 'forbidden');
  assert.equal(explainError(new Error('dial tcp: lookup api.internal on 10.0.0.2:53: no such host')).kind, 'dns');
  assert.equal(explainError(new Error('x509: certificate signed by unknown authority')).kind, 'tls');
  assert.equal(explainError(new Error('net/http: TLS handshake timeout')).kind, 'timeout');
  assert.equal(explainError(Object.assign(new Error('getting credentials: exec: executable gke-gcloud-auth-plugin not found'), { code: 'credentials' })).kind, 'auth');
  assert.equal(explainError(new Error('weird')).kind, 'other');
  assert.ok(!clusterDown(explainError(Object.assign(new Error('forbidden'), { status: 403 }))));
});

test('a context without credentials is explained as such, not as an untrusted certificate (T-022)', () => {
  const message = '“no-credentials” has no credentials: its user in the kubeconfig has no token, client certificate or sign-in command, so kubectl asked for a user name and password. Add credentials to that user in the kubeconfig (or import a kubeconfig that has them), then retry.';
  const explained = explainError({ message, status: 502 }, { context: 'no-credentials' });
  assert.equal(explained.kind, 'nocredentials');
  assert.equal(explained.title, '“no-credentials” has no credentials');
  assert.ok(clusterDown(explained), 'the whole cluster is out of reach: one clear explanation');
  assert.equal(explainError({ message: 'x509: certificate signed by unknown authority' }).kind, 'tls');
});

test('the names in a message never decide what went wrong', () => {
  const kind = (status, message, context) => explainError(Object.assign(new Error(message), { status }), { context }).kind;
  for (const name of ['wildcard-certificate', 'edge-timeout-settings', 'preauth-proxy-7d9f8', 'forbidden-planet', 'unauthorized-callback', 'x509-exporter']) {
    assert.equal(kind(404, `secrets "${name}" not found`), 'notfound', name);
    // The same through kubectl, which hands on the words and not the status.
    assert.equal(kind(502, `kubectl exited with code 1: Error from server (NotFound): secrets "${name}" not found`), 'notfound', name);
    assert.equal(kind(403, `secrets "${name}" is forbidden: User "timeout" cannot get resource "secrets" in API group "" in the namespace "certificate"`), 'forbidden', name);
    assert.equal(kind(502, `kubectl exited with code 1: Error from server (Conflict): Operation cannot be fulfilled on secrets "${name}": the object has been modified`), 'other', name);
    assert.equal(kind(502, `“${name}” has no credentials: its user in the kubeconfig has no token, client certificate or sign-in command`, name), 'nocredentials', name);
  }
  assert.equal(kind(404, 'the server could not find the metric http_timeout_total for pods'), 'notfound', 'a name without quotes, too');
  assert.ok(!clusterDown(explainError(Object.assign(new Error('secrets "wildcard-certificate" not found'), { status: 404 }))), 'the cluster answered');
});

test('an address in quotes is still named', () => {
  const refused = explainError(new Error('Get "https://10.0.0.1:6443/api/v1/pods": dial tcp 10.0.0.1:6443: connect: connection refused'));
  assert.equal(refused.kind, 'unreachable'); assert.match(refused.text, /10\.0\.0\.1:6443/);
  assert.equal(explainError(new Error('Get "https://10.0.0.1:6443/api/v1/pods": x509: certificate has expired or is not yet valid')).kind, 'tls');
  assert.equal(explainError(new Error('Get "https://10.0.0.1:6443/api/v1/pods": net/http: TLS handshake timeout')).kind, 'timeout');
});

test('a page that could not read some kinds names each with its reason', () => {
  const errors = new Map([['events', Object.assign(new Error('events is forbidden: User "x" cannot list'), { status: 403 })], ['pods', new Error('the answer broke off.')]]);
  assert.equal(couldNotRead(errors), 'Could not read events: you do not have permission for this. · Could not read pods: the answer broke off.');
  assert.equal(couldNotRead(new Map()), '');
});
