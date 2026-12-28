/** Update the visually-hidden aria-live region used by the account canvas. */
export function announce(message: string): void {
  const status = document.getElementById("layout-status");
  if (status) status.textContent = message;
}
