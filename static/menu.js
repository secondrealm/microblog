const menuToggle = document.getElementById('nav-toggle');
const primaryNavigation = document.getElementById('primary-navigation');
menuToggle.hidden = false;

function closeNavigation(restoreFocus = false) {
  menuToggle.setAttribute('aria-expanded', 'false');
  menuToggle.setAttribute('aria-label', 'Open navigation');

  if (restoreFocus) {
    menuToggle.focus();
  }
}

menuToggle.addEventListener('click', () => {
  const isExpanded = menuToggle.getAttribute('aria-expanded') === 'true';
  menuToggle.setAttribute('aria-expanded', String(!isExpanded));
  menuToggle.setAttribute('aria-label', isExpanded ? 'Open navigation' : 'Close navigation');
});

primaryNavigation.querySelectorAll('a').forEach((link) => {
  link.addEventListener('click', () => closeNavigation());
});

document.addEventListener('click', (event) => {
  if (!(event.target instanceof Node)) return;
  if (menuToggle.contains(event.target) || primaryNavigation.contains(event.target)) return;
  closeNavigation();
});

document.addEventListener('keydown', (event) => {
  if (event.key === 'Escape' && menuToggle.getAttribute('aria-expanded') === 'true') {
    closeNavigation(true);
  }
});

window.matchMedia('(max-width: 675px)').addEventListener('change', event => {
  if (!event.matches) closeNavigation();
});
