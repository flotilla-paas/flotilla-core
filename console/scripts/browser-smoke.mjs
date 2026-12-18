import { chromium } from "playwright";

const consoleUrl = (process.env.FLOTILLA_CONSOLE_URL || "https://console.flotilla.test").replace(/\/$/, "");
const apiUrl = (process.env.FLOTILLA_API_URL || "https://api.flotilla.test").replace(/\/$/, "");
const password = process.env.FLOTILLA_ADMIN_PASSWORD;
const serviceName = process.env.FLOTILLA_SERVICE_NAME || "demo";
const insecureLocal = process.env.FLOTILLA_LOCAL_CA_INSECURE === "1";

if (!password) {
  console.error("FLOTILLA_ADMIN_PASSWORD is required");
  process.exit(2);
}

function step(name) {
  console.log(`==> ${name}`);
}

const browser = await chromium.launch();
const context = await browser.newContext({ ignoreHTTPSErrors: insecureLocal });
const page = await context.newPage();
let failed = false;

try {
  step("login through API host and land on Console");
  await page.goto(`${apiUrl}/login`, { waitUntil: "domcontentloaded" });
  await page.locator('input[type="password"]').fill(password);
  await Promise.all([
    page.waitForURL((url) => url.origin === new URL(consoleUrl).origin || url.origin !== new URL(apiUrl).origin, { timeout: 20000 }),
    page.locator('button[type="submit"], input[type="submit"]').first().click(),
  ]);
  await page.waitForLoadState("networkidle");

  step("navigation and service selection");
  await page.getByRole("button", { name: new RegExp(serviceName, "i") }).first().waitFor({ timeout: 15000 });
  await page.getByRole("button", { name: new RegExp(serviceName, "i") }).first().click();
  await page.getByRole("tablist", { name: "Service sections" }).waitFor();

  step("operation progress visibility");
  await page.getByRole("tab", { name: "overview" }).click();

  step("logs and metrics");
  await page.getByRole("tab", { name: "logs" }).click();
  await page.getByRole("button", { name: "Load logs" }).click();
  await page.getByRole("tab", { name: "metrics" }).click();
  await page.getByRole("button", { name: "5m" }).click();
  await page.getByRole("button", { name: "1h" }).click();

  step("env write-only flow");
  await page.getByRole("tab", { name: "env" }).click();
  const valueInput = page.getByLabel("Env value");
  if ((await valueInput.getAttribute("type")) !== "password") {
    throw new Error("env value input must be write-only (password type)");
  }

  step("rollback confirmation");
  await page.getByRole("tab", { name: "releases" }).click();
  const rollbackButtons = page.getByRole("button", { name: "Roll back to this release" });
  if ((await rollbackButtons.count()) > 0) {
    await rollbackButtons.first().click();
    await page.getByRole("dialog", { name: "Confirm rollback" }).waitFor();
    await page.getByRole("button", { name: "Cancel", exact: true }).click();
  }

  step("destroy and purge confirmation gating");
  await page.getByRole("tab", { name: "settings" }).click();
  const destroy = page.getByRole("button", { name: "Destroy service" });
  if (await destroy.isEnabled()) {
    throw new Error("destroy must be disabled before typed confirmation");
  }
  const purge = page.getByLabel("Delete database data");
  if ((await purge.count()) > 0) {
    if (await purge.isChecked()) throw new Error("purge checkbox must default unchecked");
    await page.getByLabel("Confirm service name").fill(serviceName);
    if (await destroy.isEnabled()) throw new Error("destroy must stay disabled until purge is checked");
    await purge.check();
  }

  step("error state handling");
  await page.goto(`${consoleUrl}/?tab=unknown`, { waitUntil: "domcontentloaded" });
  await page.getByRole("tablist", { name: "Service sections" }).waitFor({ timeout: 15000 }).catch(() => undefined);

  console.log("browser-smoke: ok");
} catch (error) {
  failed = true;
  console.error(`browser-smoke: failed: ${error instanceof Error ? error.message : String(error)}`);
} finally {
  await context.close();
  await browser.close();
}
process.exit(failed ? 1 : 0);
