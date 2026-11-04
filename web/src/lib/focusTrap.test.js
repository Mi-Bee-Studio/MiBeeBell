import { describe, it, expect } from 'vitest';
import { nextFocus } from './focusTrap.js';

// focusTrap.js models the modal Tab cycle over an ordered focusable
// list: indices only, so the decision logic is testable without DOM.
// active: index of the focused element, -1 = outside/nothing focused.
describe('nextFocus', () => {
  const els = [0, 1, 2, 3]; // 4 focusables

  it('Tab moves forward within bounds', () => {
    expect(nextFocus(els, 0, false)).toBe(1);
    expect(nextFocus(els, 2, false)).toBe(3);
  });
  it('Tab on last wraps to first', () => {
    expect(nextFocus(els, 3, false)).toBe(0);
  });
  it('Shift+Tab on first wraps to last', () => {
    expect(nextFocus(els, 0, true)).toBe(3);
  });
  it('Shift+Tab moves backward within bounds', () => {
    expect(nextFocus(els, 2, true)).toBe(1);
  });
  it('focus outside the dialog enters at first (Tab) / last (Shift+Tab)', () => {
    expect(nextFocus(els, -1, false)).toBe(0);
    expect(nextFocus(els, -1, true)).toBe(3);
  });
  it('single focusable always lands on it', () => {
    expect(nextFocus([0], -1, false)).toBe(0);
    expect(nextFocus([0], 0, true)).toBe(0);
  });
  it('empty list is a no-op sentinel', () => {
    expect(nextFocus([], -1, false)).toBe(-1);
  });
});
