import { chromium } from "playwright";

const consoleUrl = (process.env.FLOTILLA_CONSOLE_URL || "https://console.flotilla.test").replace(/\/$/, "");
const apiUrl = (process.env.FLOTILLA_API_URL || "https://api.flotilla.test").replace(/\/$/, "");
const password = process.env.FLOTILLA_ADMIN_PASSWORD;
const serviceName = process.env.FLOTILLA_SERVICE_NAME || "demo";
const insecureLocal = process.env.FLOTILLA_LOCAL_CA_INSECURE === "1";
const executablePath = process.env.FLOTILLA_CHROMIUM_EXECUTABLE || undefined;
const noSandbox = process.env.FLOTILLA_CHROMIUM_NO_SANDBOX === "1" || (typeof process.getuid === "function" && process.getuid() === 0);

if (!password) {
  console.error("FLOTILLA_ADMIN_PASSWORD is required");
  process.exit(2);
}

function step(name) {
  console.log(`==> ${name}`);
}

const browser = await chromium.launch({
  ...(executablePath ? { executablePath } : {}),
  ...(noSandbox ? { args: ["--no-sandbox"] } : {}),
});
const context = await browser.newContext({ ignoreHTTPSErrors: insecureLocal });
const page = await context.newPage();
const consoleErrors = [];
page.on("pageerror", (error) => consoleErrors.push(`pageerror: ${error.message}`));
page.on("response", (response) => {
  if (response.status() >= 400) consoleErrors.push(`http ${response.status()}: ${response.url()}`);
});
let failed = false;

try {
  step("login through API host and land on Console");
  await page.goto(`${apiUrl}/login`, { waitUntil: "domcontentloaded" });
  await page.locator('input[name="username"]').fill("admin");
  await page.locator('input[type="password"]').fill(password);
  await Promise.all([
    page.waitForURL((url) => url.origin === new URL(consoleUrl).origin, { timeout: 20000 }),
    page.locator('button[type="submit"], input[type="submit"]').first().click(),
  ]);
  await page.waitForLoadState("networkidle");

  step("navigation and service selection");
  await page.getByRole("button", { name: new RegExp(serviceName, "i") }).first().waitFor({ timeout: 20000 });
  await page.getByRole("button", { name: new RegExp(serviceName, "i") }).first().click();
  await page.getByRole("tablist", { name: "Service views" }).waitFor();

  step("operation progress visibility");
  await page.getByRole("tab", { name: "Overview" }).click();
  await page.getByRole("heading", { name: "Service health" }).waitFor();

  step("logs and metrics");
  await page.getByRole("tab", { name: "Logs" }).click();
  await page.getByRole("heading", { name: "Runtime logs" }).waitFor();
  await page.getByRole("button", { name: "Refresh" }).click();
  await page.getByText(/Latest 1,000 lines maximum/).waitFor();
  await page.getByRole("tab", { name: "Metrics" }).click();
  await page.getByRole("heading", { name: "Metrics" }).waitFor();
  await page.getByRole("button", { name: "5m" }).click();
  await page.getByRole("button", { name: "1h" }).click();

  step("env write-only flow");
  await page.getByRole("tab", { name: "Env" }).click();
  await page.getByText(/Saved values are write-only/).waitFor();
  await page.getByRole("button", { name: "Set variable" }).click();
  const envDialog = page.getByRole("dialog", { name: "Set env variable" });
  await envDialog.waitFor();
  const valueInput = envDialog.getByLabel(/New value/);
  if ((await valueInput.getAttribute("type")) !== "password") {
    throw new Error("env value input must be write-only (password type)");
  }
  await envDialog.getByRole("button", { name: "Close", exact: true }).click();

  step("release detail and rollback confirmation");
  await page.getByRole("tab", { name: "Releases" }).click();
  await page.getByRole("heading", { name: "Release history" }).waitFor();
  const releaseLink = page.locator("ul li button.font-mono").first();
  if ((await releaseLink.count()) > 0) {
    await releaseLink.click();
    await page.getByRole("button", { name: "Back to releases" }).waitFor();
    const rollback = page.getByRole("button", { name: "Roll back to this release" });
    if ((await rollback.count()) > 0 && (await rollback.first().isEnabled())) {
      await rollback.first().click();
      const rollbackDialog = page.getByRole("dialog", { name: "Roll back release" });
      await rollbackDialog.waitFor();
      await rollbackDialog.getByText("Current active").waitFor();
      await rollbackDialog.getByText("Rollback target").waitFor();
      await rollbackDialog.getByRole("button", { name: "Close", exact: true }).click();
    }
    await page.getByRole("button", { name: "Back to releases" }).click();
  }

  step("destroy and purge confirmation gating");
  await page.getByRole("tab", { name: "Settings" }).click();
  await page.getByRole("heading", { name: "Destroy service" }).waitFor();
  await page.getByRole("button", { name: "Destroy service" }).click();
  const destroyDialog = page.getByRole("dialog", { name: "Destroy service" });
  await destroyDialog.waitFor();
  const destroyButton = destroyDialog.getByRole("button", { name: "Destroy service" });
  if (await destroyButton.isEnabled()) {
    throw new Error("destroy must be disabled before typed confirmation");
  }
  const purge = destroyDialog.getByLabel("Delete persistent data");
  if ((await purge.count()) > 0) {
    if (await purge.isChecked()) throw new Error("purge checkbox must default unchecked");
    await destroyDialog.getByLabel(new RegExp(`Type ${serviceName} to confirm`)).fill(serviceName);
    if (await destroyButton.isEnabled()) throw new Error("destroy must stay disabled until purge is checked");
    await purge.check();
  } else {
    await destroyDialog.getByLabel(new RegExp(`Type ${serviceName} to confirm`)).fill(serviceName);
  }
  if (!(await destroyButton.isEnabled())) throw new Error("destroy did not enable after confirmation");
  await destroyDialog.getByRole("button", { name: "Close", exact: true }).click();

  step("error state handling");
  await page.goto(`${consoleUrl}/#view=unknown`, { waitUntil: "domcontentloaded" });
  await page.getByText("This view is unavailable").waitFor({ timeout: 20000 });

  console.log("browser-smoke: ok");
} catch (error) {
  failed = true;
  console.error(`browser-smoke: failed: ${error instanceof Error ? error.message : String(error)}`);
  console.error(`browser-smoke: url: ${page.url()}`);
  const body = await page.locator("body").innerText().catch(() => "");
  console.error(`browser-smoke: body: ${body.slice(0, 400).replace(/\s+/g, " ")}`);
  if (consoleErrors.length > 0) console.error(`browser-smoke: errors: ${consoleErrors.slice(0, 8).join("; ")}`);
} finally {
  await context.close();
  await browser.close();
}
process.exit(failed ? 1 : 0);
