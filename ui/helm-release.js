// A Helm release as the details panel shows it. Opened from Helm › Releases or Fleet the panel gets the
// list row (`helm list`: chart, app_version, status, revision, updated); opened from a reference that
// knows only the name and namespace (a Timeline row) it fills those from the newest revision of the
// release's history, so the Overview never says "Revision undefined".
export function completeRelease(release, history) {
  const latest = (history || []).reduce((best, entry) => (Number(entry?.revision) > Number(best?.revision ?? -Infinity) ? entry : best), null);
  if (!latest) return release;
  const out = { ...release };
  if (out.revision === undefined || out.revision === null || out.revision === '') out.revision = latest.revision;
  for (const [key, value] of [['chart', latest.chart], ['status', latest.status], ['updated', latest.updated], ['app_version', latest.app_version]]) {
    if ((out[key] === undefined || out[key] === null || out[key] === '') && !(key === 'app_version' && out.appVersion)) out[key] = value;
  }
  return out;
}
