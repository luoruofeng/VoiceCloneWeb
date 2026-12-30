import { expect, test } from "@playwright/test";

test.describe("VoiceClone Studio E2E", () => {
	test("renders Home Workspace with COOP/COEP isolation and 8-step flow entry", async ({ page }) => {
		const resp = await page.goto("/");
		expect(resp?.headers()["cross-origin-opener-policy"]).toBe("same-origin");
		expect(resp?.headers()["cross-origin-embedder-policy"]).toBe("require-corp");

		await expect(page.getByText("VoiceClone Studio")).toBeVisible();
		await expect(page.locator('input[type="file"]')).toBeAttached();
	});
});
