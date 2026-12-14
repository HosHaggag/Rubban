// The Review step of the YAML editors without the DOM: one request to /api/apply/preview and what the
// panel under the editor should show afterwards. Pure apart from the request it is handed.

// yaml: the text that was reviewed. request(yaml) answers the preview or throws. current() is the
// editor's text now. Returns { kind: 'answer', answer } | { kind: 'stale' } | { kind: 'error', message }.
// A failed request is an outcome for the panel, never left as the "Asking…" line.
export async function runReview({ yaml, request, current }) {
  let answer;
  try {
    answer = await request(yaml);
  } catch (error) {
    if (current() !== yaml) return { kind: 'stale' };
    return { kind: 'error', message: String(error?.message || error || 'The review failed.') };
  }
  // Typing while the review ran: it no longer describes the editor.
  if (current() !== yaml) return { kind: 'stale' };
  return { kind: 'answer', answer };
}
