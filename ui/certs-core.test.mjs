import test from 'node:test';
import assert from 'node:assert/strict';
import { certExpiry, secretCertProblem, certificateProblem } from './certs-core.js';

const NOW = Date.parse('2026-12-14T22:00:00Z');
const inDays = d => new Date(NOW + d * 86_400_000).toISOString();
const secret = (days, extra = {}) => ({ metadata: { name: 'shop-tls', namespace: 'shop' }, type: 'kubernetes.io/tls', tlsCertificate: { notAfter: inDays(days), subject: 'CN=shop.example.com', dnsNames: ['shop.example.com', 'www.shop.example.com'], selfSigned: false, ...extra } });

test('expiry levels: 14 days warns, 3 days or expired is critical', () => {
  assert.equal(certExpiry(inDays(30), NOW).level, '');
  assert.equal(certExpiry(inDays(13.5), NOW).level, 'warning');
  assert.equal(certExpiry(inDays(2.5), NOW).level, 'critical');
  assert.equal(certExpiry(inDays(-1.5), NOW).text, 'expired 1 day ago');
  assert.equal(certExpiry(inDays(0.25), NOW).text, 'expires in 6 h');
  assert.equal(certExpiry('not a date', NOW), null);
});

test('Problems wording for TLS Secrets and cert-manager Certificates', () => {
  const warn = secretCertProblem(secret(10), NOW);
  assert.deepEqual(warn, { severity: 'warning', title: 'Certificate expiring', detail: 'shop.example.com, www.shop.example.com: expires in 10 days (2026-12-24)' });
  assert.equal(secretCertProblem(secret(-2, { selfSigned: true }), NOW).title, 'Certificate expired');
  assert.match(secretCertProblem(secret(-2, { selfSigned: true }), NOW).detail, /self-signed$/);
  assert.equal(secretCertProblem(secret(60), NOW), null);
  assert.equal(secretCertProblem({ type: 'Opaque' }, NOW), null);
  const cert = (days, ready = 'True', message = '') => ({ spec: { dnsNames: ['api.example.com'], secretName: 'api-tls' }, status: { notAfter: inDays(days), renewalTime: inDays(days - 30), conditions: [{ type: 'Ready', status: ready, reason: ready === 'True' ? 'Ready' : 'Failed', message }] } });
  assert.equal(certificateProblem(cert(60), NOW), null);
  assert.match(certificateProblem(cert(2), NOW).detail, /^api\.example\.com: expires in 2 days; cert-manager renews it from/);
  const stuck = certificateProblem(cert(60, 'False', 'Issuing certificate as Secret does not exist'), NOW);
  assert.deepEqual(stuck, { severity: 'warning', title: 'Certificate not ready', detail: 'api.example.com: Issuing certificate as Secret does not exist' });
});
