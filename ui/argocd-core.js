// What the Argo CD Sync dialog opens with and what it sends, and whether auto-sync is on. Pure.
// Argo CD takes the sync options and the retry of an operation from the operation and not from the
// application, so the dialog opens with the application's own: what is ticked is what will apply.
export const SYNC_FLAGS = [
  ['prune', 'Prune', 'Delete resources that are no longer defined in Git'],
  ['dryRun', 'Dry run', 'Preview the sync without changing the cluster'],
  ['applyOnly', 'Apply only', 'Skip pre/post-sync hooks'],
  ['force', 'Force', 'Delete and re-create resources that cannot be patched'],
];
// The box, its label and the option it stands for in spec.syncPolicy.syncOptions.
export const SYNC_OPTIONS = [
  ['skipSchemaValidation', 'Skip schema validation', 'Validate=false'], ['createNamespace', 'Auto-create namespace', 'CreateNamespace=true'], ['pruneLast', 'Prune last', 'PruneLast=true'],
  ['applyOutOfSyncOnly', 'Apply out-of-sync only', 'ApplyOutOfSyncOnly=true'], ['respectIgnoreDifferences', 'Respect ignore differences', 'RespectIgnoreDifferences=true'],
  ['serverSideApply', 'Server-side apply', 'ServerSideApply=true'], ['replace', 'Replace', 'Replace=true'],
];
const PROPAGATION = 'PrunePropagationPolicy';
const nameOf = option => String(option).split('=')[0];
const WITH_A_FIELD = new Set([PROPAGATION, ...SYNC_OPTIONS.map(([, , option]) => nameOf(option))]);

// Whether an application's resources are in the cluster that holds the application itself: with one Argo CD
// for several clusters they are often in another one, where Rubban cannot tell which context that is.
export function runsHere(app) {
  const { name, server } = app?.spec?.destination || {};
  return name ? name === 'in-cluster' : /^https:\/\/kubernetes\.default\.svc\/?$/.test(server || '');
}
// The cluster an application deploys to, as its destination names it.
export const destinationCluster = app => app?.spec?.destination?.name || (runsHere(app) ? 'in-cluster' : app?.spec?.destination?.server?.replace(/^https?:\/\//, '') || 'no cluster');

// What the application declares, as the dialog shows it. others: options without a box, which apply as
// they are. retryLimit is '' when the application's own limit does not fit the field, which then shows
// it as retryHint (-1 is no limit).
export function syncDefaults(app) {
  const own = app?.spec?.syncPolicy?.syncOptions || [];
  const limit = Number(app?.spec?.syncPolicy?.retry?.limit) || 0;
  return {
    ticked: Object.fromEntries(SYNC_OPTIONS.map(([name, , option]) => [name, own.includes(option)])),
    prunePropagationPolicy: own.find(option => nameOf(option) === PROPAGATION)?.split('=')[1] || '',
    retry: limit !== 0, retryLimit: limit === 0 ? 5 : limit > 0 && limit <= 100 ? limit : '', retryHint: limit < 0 ? '∞' : String(limit),
    others: own.filter(option => !WITH_A_FIELD.has(nameOf(option))),
  };
}

// The options of the request, from the dialog's FormData. For one application every box counts, ticked
// or not; several keep their own options, and only what is ticked is added.
export function syncOptionsSent(data, single) {
  const on = name => data.get(name) === 'on';
  const sent = Object.fromEntries(SYNC_FLAGS.map(([name]) => [name, on(name)]));
  for (const [name] of SYNC_OPTIONS) if (single || on(name)) sent[name] = on(name);
  if (single || data.get('prunePropagationPolicy')) sent.prunePropagationPolicy = data.get('prunePropagationPolicy') || '';
  if (single || on('retry')) { sent.retry = on('retry'); sent.retryLimit = Number(data.get('retryLimit')) || undefined; }
  return sent;
}

// Auto-sync is on when it is declared and not switched off with enabled: false (Argo CD 3.1 and later).
// text: "On · prune · self-heal" or "Off".
export function autoSync(app) {
  const automated = app?.spec?.syncPolicy?.automated;
  const on = Boolean(automated) && automated.enabled !== false;
  return { on, text: on ? `On${automated.prune ? ' · prune' : ''}${automated.selfHeal ? ' · self-heal' : ''}` : 'Off' };
}
