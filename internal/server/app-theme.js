  // Apply the persisted light mode before first paint (dark is the default).
  try { if (localStorage.getItem('umbralink-mode') === 'light') document.documentElement.dataset.mode = 'light'; } catch (e) {}
