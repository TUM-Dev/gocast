import { flushPromises, mount } from "@vue/test-utils";
import { beforeEach, describe, expect, it, vi } from "vitest";

import CourseTokenView from "./CourseTokenView.vue";

const m = vi.hoisted(() => ({
  query: { token: "secret" } as Record<string, unknown>,
  user: null as { id: number } | null,
  redirectToLogin: vi.fn(),
  fetchCourseByToken: vi.fn(),
  optIn: vi.fn(),
}));
vi.mock("vue-router", () => ({ useRoute: () => ({ query: m.query }) }));
vi.mock("@/stores/auth", () => ({
  useAuthStore: () => ({ load: () => Promise.resolve(m.user) }),
  redirectToLogin: m.redirectToLogin,
}));
vi.mock("@/lib/course-token", async (orig) => ({
  ...(await orig<typeof import("@/lib/course-token")>()),
  fetchCourseByToken: m.fetchCourseByToken,
  optInCourseByToken: m.optIn,
}));

const course = { id: 3, name: "Golang", slug: "godev", year: 2026, term: "W", optedOut: true };

beforeEach(() => {
  vi.clearAllMocks();
  m.query = { token: "secret" };
  m.user = null;
  m.fetchCourseByToken.mockResolvedValue(course);
  m.optIn.mockResolvedValue(undefined);
});

describe("CourseTokenView", () => {
  it.each(["opt-in", "opt-out"] as const)("sends a signed-out visitor to login before %s", async (mode) => {
    mount(CourseTokenView, { props: { mode } });
    await flushPromises();

    expect(m.redirectToLogin).toHaveBeenCalledOnce();
    expect(m.fetchCourseByToken).not.toHaveBeenCalled();
  });

  it("names a link without a token instead of asking to sign in", async () => {
    m.query = {};
    const wrapper = mount(CourseTokenView, { props: { mode: "opt-in" } });
    await flushPromises();

    expect(m.redirectToLogin).not.toHaveBeenCalled();
    expect(wrapper.get("[role=alert]").text()).toContain("no token");
  });

  it("lets a signed-in lecturer enable the course", async () => {
    m.user = { id: 1 };
    const wrapper = mount(CourseTokenView, { props: { mode: "opt-in" } });
    await flushPromises();

    expect(m.redirectToLogin).not.toHaveBeenCalled();
    await wrapper.get("button").trigger("click");
    await flushPromises();

    expect(m.optIn).toHaveBeenCalledWith("secret");
    expect(wrapper.get("[role=status]").text()).toContain("enabled");
  });
});
