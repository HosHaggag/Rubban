import test from 'node:test';
import assert from 'node:assert/strict';
import { placeMenu } from './menus-core.js';

const WINDOW = { width: 1000, height: 700 };
const SIZE = { width: 200, height: 300 };
const covers = (place, size, point) => point.x >= place.left && point.x <= place.left + size.width && point.y >= place.top && point.y <= place.top + (place.height ?? size.height);

test('a menu opens with its corner 2 px from the pointer', () => {
  assert.deepEqual(placeMenu({ x: 300, y: 100 }, SIZE, WINDOW), { left: 302, top: 102 });
});

test('at the right edge it opens to the left of the pointer', () => {
  assert.deepEqual(placeMenu({ x: 990, y: 100 }, SIZE, WINDOW), { left: 788, top: 102 });
});

test('without room below it opens above the pointer, a row away from its last item', () => {
  assert.deepEqual(placeMenu({ x: 300, y: 600 }, SIZE, WINDOW), { left: 302, top: 272 });
});

test('in a window too low for the menu it scrolls inside the larger side', () => {
  assert.deepEqual(placeMenu({ x: 300, y: 100 }, SIZE, { width: 1000, height: 320 }), { left: 302, top: 102, height: 210 });
  assert.deepEqual(placeMenu({ x: 300, y: 250 }, SIZE, { width: 1000, height: 320 }), { left: 302, top: 8, height: 214 });
});

test('wherever the pointer is, the menu is inside the window and never under the pointer', () => {
  for (const viewport of [WINDOW, { width: 640, height: 480 }, { width: 320, height: 240 }]) for (let x = 0; x <= viewport.width; x += 20) for (let y = 0; y <= viewport.height; y += 20) {
    const place = placeMenu({ x, y }, SIZE, viewport); const height = place.height ?? SIZE.height;
    assert.ok(place.left >= 0 && place.top >= 0 && place.left + SIZE.width <= viewport.width && place.top + height <= viewport.height, `${x},${y} in ${viewport.width}x${viewport.height}: ${JSON.stringify(place)}`);
    assert.ok(!covers(place, SIZE, { x, y }), `under the pointer at ${x},${y} in ${viewport.width}x${viewport.height}`);
  }
});
