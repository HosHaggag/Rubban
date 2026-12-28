// Palette resource search: the server ranks; the client only groups and decides who to ask. Pure.
import { kindsText } from './commands.js';

// Distinct clusters that have a tab open, in tab order.
export const searchContexts = tabs => [...new Set((tabs || []).map(tab => tab.context).filter(Boolean))];

// Results of one cluster grouped by kind, kinds in order of their best result.
export function groupByKind(results) {
  const groups = [];
  for (const result of results || []) {
    let group = groups.find(item => item.resource === result.resource);
    if (!group) { group = { resource: result.resource, kind: result.kind, items: [] }; groups.push(group); }
    group.items.push(result);
  }
  return groups;
}

// The small text under a result: namespace and status.
// What matched (an IP or an image) leads when it was not the name.
export const resultDetail = result => [result.matched, result.namespace, result.status].filter(Boolean).join(' · ');

// What the server could not read, with the first reason: "Pods could not be searched: …", or ''. Kinds the
// identity may not list are not among them.
export const notSearched = failed => (failed?.length ? `${kindsText(failed.map(item => item.resource))} could not be searched: ${failed[0].error}` : '');
export const nothingFound = (query, failed) => `No ${failed?.length ? 'other ' : ''}name or app label in this cluster contains “${query}”.`;

export const searchable = query => query.trim().length >= 2;
