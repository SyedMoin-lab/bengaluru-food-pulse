/** Number and time formats shared by the Treasury cards and table. */

/** Minutes after midnight as a clock time: 10:42 AM. */
export function formatTime(minutes: number) {
  const hours = Math.floor(minutes / 60);
  const hour = hours % 12 === 0 ? 12 : hours % 12;
  const minute = String(minutes % 60).padStart(2, "0");
  return `${String(hour).padStart(2, "0")}:${minute} ${hours < 12 ? "AM" : "PM"}`;
}

/** A sum of a series. */
export function total(values: number[]) {
  return values.reduce((sum, value) => sum + value, 0);
}

/** The mean of a series, rounded to whole units. */
export function average(values: number[]) {
  return Math.round(total(values) / (values.length || 1));
}
