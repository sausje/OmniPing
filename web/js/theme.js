// Applies the saved theme before the first paint, so the page never flashes.
// Not a module: those only run after the page has been read.
try {
  const t = localStorage.getItem('op-theme');
  if (t === 'light' || t === 'dark') document.documentElement.dataset.theme = t;
} catch { /* storage is off */ }
