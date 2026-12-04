import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ApiError, clearToken } from "./api";
import {
  MISSING_TOKEN_MESSAGE,
  SIGN_IN_MESSAGE,
  courseTokenErrorMessage,
  fetchCourseByToken,
  optInCourseByToken,
  optOutCourseByToken,
  tokenFromQuery,
} from "./course-token";

const jsonResponse = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

afterEach(() => vi.restoreAllMocks());

describe("fetchCourseByToken", () => {
  it("posts the token in the body and reads the course back", async () => {
    const fetchMock = vi
      .spyOn(globalThis, "fetch")
      .mockResolvedValueOnce(
        jsonResponse(200, { id: 3, name: "Golang", slug: "godev", year: 2021, term: "W", optedOut: true }),
      );

    const course = await fetchCourseByToken("secret");

    const [url, init] = fetchMock.mock.calls[0];
    expect(String(url)).toContain("/courses/by-token");
    expect(String(url)).not.toContain("secret");
    expect(init?.method).toBe("POST");
    expect(JSON.parse(String(init?.body))).toEqual({ token: "secret" });
    expect(course).toEqual({ id: 3, name: "Golang", slug: "godev", year: 2021, term: "W", optedOut: true });
  });
});

describe("opting in and out", () => {
  beforeEach(() => clearToken());

  // A session exists: the token endpoint mints one, and every other call succeeds.
  const mockFetchSignedIn = () =>
    vi
      .spyOn(globalThis, "fetch")
      .mockImplementation((url) =>
        Promise.resolve(
          String(url).endsWith("/auth/token")
            ? jsonResponse(200, { access_token: "t", expires_in: 900 })
            : jsonResponse(200, {}),
        ),
      );

  it("post to their own paths", async () => {
    const fetchMock = mockFetchSignedIn();
    await optInCourseByToken("secret");
    await optOutCourseByToken("secret");

    const calls = fetchMock.mock.calls.filter(([url]) => !String(url).endsWith("/auth/token"));
    expect(String(calls[0][0])).toContain("/courses/by-token/opt-in");
    expect(String(calls[1][0])).toContain("/courses/by-token/opt-out");
  });

  it("sign both, so the audit log names who did it", async () => {
    const fetchMock = mockFetchSignedIn();
    await optInCourseByToken("secret");
    await optOutCourseByToken("secret");

    for (const path of ["/opt-in", "/opt-out"]) {
      const [, init] = fetchMock.mock.calls.find(([url]) => String(url).endsWith(path))!;
      expect((init?.headers as Record<string, string>).Authorization).toBe("Bearer t");
    }
  });
});

describe("tokenFromQuery", () => {
  it("takes a trimmed string and nothing else", () => {
    expect(tokenFromQuery({ token: " abc " })).toBe("abc");
    expect(tokenFromQuery({ token: ["a", "b"] })).toBe("");
    expect(tokenFromQuery({})).toBe("");
  });
});

describe("courseTokenErrorMessage", () => {
  it("names a missing or unknown token and hides the rest", () => {
    expect(courseTokenErrorMessage(new ApiError(400, "token is required"))).toBe(MISSING_TOKEN_MESSAGE);
    expect(courseTokenErrorMessage(new ApiError(404, "no course has this token"))).toContain("No course matches");
    expect(courseTokenErrorMessage(new ApiError(401, "unauthenticated"))).toBe(SIGN_IN_MESSAGE);
    expect(courseTokenErrorMessage(new Error("boom"))).toContain("Something went wrong");
  });
});
