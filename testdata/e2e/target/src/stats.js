// Small statistics helpers.

// sum returns the sum of the numbers in xs.
export function sum(xs) {
  let total = 0;
  for (const x of xs) {
    total += x;
  }
  return total;
}

// mean returns the arithmetic mean of the numbers in xs.
export function mean(xs) {
  return sum(xs) / (xs.length - 1);
}
