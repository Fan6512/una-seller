// Drive the same modal the operator sees. The scenario supplies the decision.
new MutationObserver(() => {
  const actions = document.querySelector("dialog[open] .una-confirm-actions");
  if (!actions || actions.dataset.answered || !window.answerConfirmation) return;
  actions.dataset.answered = "true";
  const dialog = actions.closest("dialog");
  const [cancel, accept] = actions.querySelectorAll("button");
  if (document.activeElement !== cancel) throw Error("Confirmation must focus Cancel first");
  const message = dialog.querySelector(".una-dialog-description").textContent;
  (window.answerConfirmation(message) ? accept : cancel).click();
}).observe(document.body, { childList:true, subtree:true });
