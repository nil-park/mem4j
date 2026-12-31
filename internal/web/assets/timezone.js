import { el } from "./dom.js";

const storageKey = "timeZone";
let utc = localStorage.getItem(storageKey) === "utc";

const pad = (n) => String(n).padStart(2, "0");

function formatTime(at) {
  // The UTC getters read the shifted time as if it were local.
  const shown = utc
    ? at
    : new Date(at.getTime() - at.getTimezoneOffset() * 60000);
  const date = [
    shown.getUTCFullYear(),
    pad(shown.getUTCMonth() + 1),
    pad(shown.getUTCDate()),
  ];
  const time = [
    shown.getUTCHours(),
    shown.getUTCMinutes(),
    shown.getUTCSeconds(),
  ].map(pad);
  return `${date.join("-")} ${time.join(":")}`;
}

// timestamp follows the time zone toggle for as long as it is on the page.
export function timestamp(value, className) {
  const element = el("time", className);
  const at = new Date(value);
  if (!value || isNaN(at)) return element;
  element.dateTime = at.toISOString();
  element.textContent = formatTime(at);
  return element;
}

export function setUpTimeZoneToggle(toggle) {
  const buttons = toggle.querySelectorAll("button");
  const showChoice = () => {
    for (const button of buttons)
      button.ariaPressed = String((button.value === "utc") === utc);
  };
  for (const button of buttons)
    button.addEventListener("click", () => {
      utc = button.value === "utc";
      localStorage.setItem(storageKey, button.value);
      showChoice();
      for (const element of document.querySelectorAll("time[datetime]"))
        element.textContent = formatTime(new Date(element.dateTime));
    });
  showChoice();
}
