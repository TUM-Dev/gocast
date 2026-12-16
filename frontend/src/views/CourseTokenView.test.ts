import { flushPromises, mount } from "@vue/test-utils";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { ApiError } from "@/lib/api";
import CourseTokenView from "./CourseTokenView.vue";

const m = vi.hoisted(() => ({
  redirectToLogin: vi.fn(),
  fetchCourseByToken: vi.fn(),
  optIn: vi.fn(),
}));
vi.mock("vue-router", () => ({ useRoute: () => ({ query: { token: "secret" } }) }));
vi.mock("@/stores/auth", () => ({ redirectToLogin: m.redirectToLogin }));
vi.mock("@/lib/course-token", async (orig) => ({
  ...(await orig<typeof import("@/lib/course-token")>()),
  fetchCourseByToken: m.fetchCourseByToken,
  optInCourseByToken: m.optIn,
}));

const course = { id: 3, name: "Golang", slug: "godev", year: 2026, term: "W", optedOut: true };

async function enable() {
  const wrapper = mount(CourseTokenView, { props: { mode: "opt-in" } });
  await flushPromises();
  await wrapper.get("button").trigger("click");
  await flushPromises();
  return wrapper;
}

beforeEach(() => {
  vi.clearAllMocks();
  m.fetchCourseByToken.mockResolvedValue(course);
});

describe("CourseTokenView", () => {
  it("enables the course", async () => {
    m.optIn.mockResolvedValue(undefined);
    const wrapper = await enable();

    expect(m.optIn).toHaveBeenCalledWith("secret");
    expect(wrapper.get("[role=status]").text()).toContain("enabled");
  });

  it("sends the lecturer to sign in again when the session ran out on the page", async () => {
    m.optIn.mockRejectedValue(new ApiError(401, "unauthenticated"));
    const wrapper = await enable();

    expect(m.redirectToLogin).toHaveBeenCalledOnce();
    expect(wrapper.find("[role=alert]").exists()).toBe(false);
  });
});
