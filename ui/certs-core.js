// When a certificate expires, from the derived fields the backend attaches to a TLS Secret
// (tlsCertificate) or from a cert-manager Certificate's status. Pure.
const DAY = 86_400_000;
export const CERT_WARN_DAYS = 14;
export const CERT_CRITICAL_DAYS = 3;

// { at, ms, level, text } for a notAfter time: 'critical' within 3 days or expired, 'warning' within 14.
export function certExpiry(notAfter, now = Date.now()) {
  const at = Date.parse(notAfter);
  if (!Number.isFinite(at)) return null;
  const ms = at - now;
  const days = Math.floor(Math.abs(ms) / DAY);
  const span = days >= 1 ? `${days} day${days === 1 ? '' : 's'}` : `${Math.max(1, Math.round(Math.abs(ms) / 3_600_000))} h`;
  const level = ms <= CERT_CRITICAL_DAYS * DAY ? 'critical' : ms <= CERT_WARN_DAYS * DAY ? 'warning' : '';
  return { at, ms, level, text: ms < 0 ? `expired ${span} ago` : `expires in ${span}` };
}

const names = info => (info?.dnsNames?.length ? info.dnsNames.slice(0, 3).join(', ') + (info.dnsNames.length > 3 ? ` and ${info.dnsNames.length - 3} more` : '') : info?.subject || '');

// The Problems record parts for a TLS Secret, or null when it is not close to expiring.
export function secretCertProblem(secret, now = Date.now()) {
  const info = secret?.tlsCertificate;
  const expiry = info && certExpiry(info.notAfter, now);
  if (!expiry?.level) return null;
  return { severity: expiry.level, title: expiry.ms < 0 ? 'Certificate expired' : 'Certificate expiring', detail: `${names(info) ? `${names(info)}: ` : ''}${expiry.text} (${new Date(expiry.at).toISOString().slice(0, 10)})${info.selfSigned ? ', self-signed' : ''}` };
}

// The same for a cert-manager Certificate: its status.notAfter, and a Ready condition that is False.
export function certificateProblem(cert, now = Date.now()) {
  const ready = (cert?.status?.conditions || []).find(c => c.type === 'Ready');
  const expiry = certExpiry(cert?.status?.notAfter, now);
  const hosts = (cert?.spec?.dnsNames || []).slice(0, 3).join(', ');
  if (expiry?.level) return { severity: expiry.level, title: expiry.ms < 0 ? 'Certificate expired' : 'Certificate expiring', detail: `${hosts ? `${hosts}: ` : ''}${expiry.text}${ready?.status === 'False' ? `; not ready: ${ready.message || ready.reason || ''}` : cert?.status?.renewalTime ? `; cert-manager renews it from ${String(cert.status.renewalTime).slice(0, 10)}` : ''}` };
  if (ready?.status === 'False') return { severity: 'warning', title: 'Certificate not ready', detail: `${hosts ? `${hosts}: ` : ''}${ready.message || ready.reason || 'cert-manager reports it is not ready'}` };
  return null;
}
