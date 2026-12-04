import { expect, test } from "@playwright/test";

import { login } from "./helpers";
import { users } from "./seed";

/**
 * The pages a lecturer reaches from the course-import mail: /edit-course?token= and
 * /edit-course/opt-out?token=. The fixture's courses carry no token, so what is
 * covered is the shell, the detour through login, a link without a token and a token
 * no course has; the opt-in and opt-out themselves are unit tested on both sides.
 */

test.describe("the course token pages", () => {
  // A plain request rather than page.goto: in a browser the shell redirects a
  // signed-out visitor to login, which would interrupt the next navigation.
  test("are served the SPA shell without a session", async ({ request }) => {
    for (const path of ["/edit-course?token=x", "/edit-course/opt-out?token=x"]) {
      const response = await request.get(path);
      expect(response.status()).toBe(200);
      expect(await response.text()).toContain("/spa-assets/");
    }
  });

  test("send a signed-out visitor to login and back to the same link", async ({ page }) => {
    for (const path of ["/edit-course?token=x", "/edit-course/opt-out?token=x"]) {
      await page.goto(path);
      await expect(page).toHaveURL(`/login?return=${encodeURIComponent(path)}`);
    }
  });

  test("say when the link carries no token", async ({ page }) => {
    await page.goto("/edit-course");
    await expect(page.getByRole("alert")).toContainText("carries no token");
  });

  test("say when no course matches the token, on both pages", async ({ page }) => {
    await login(page, users.prof1, "/edit-course?token=not-a-token");
    await expect(page.getByRole("heading", { name: "Enable your course" })).toBeVisible();
    await expect(page.getByRole("alert")).toContainText("No course matches this link");

    await page.goto("/edit-course/opt-out?token=not-a-token");
    await expect(page.getByRole("heading", { name: "Opt out of your course" })).toBeVisible();
    await expect(page.getByRole("alert")).toContainText("No course matches this link");
    await expect(page.getByRole("button", { name: "Confirm" })).toHaveCount(0);
  });
});
