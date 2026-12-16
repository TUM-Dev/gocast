import { flushPromises, mount } from "@vue/test-utils";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { CourseLecture } from "@/lib/course-lectures";
import LectureEditor from "./LectureEditor.vue";

const api = vi.hoisted(() => ({ updateLecture: vi.fn(), updateLectureSeries: vi.fn() }));
vi.mock("@/lib/course-lectures", async (orig) => ({
  ...(await orig<typeof import("@/lib/course-lectures")>()),
  ...api,
}));

const lecture = (over: Partial<CourseLecture> = {}): CourseLecture => ({
  id: 7,
  courseId: 1,
  name: "VL",
  description: "",
  start: new Date("2026-12-09T15:00:00Z"),
  end: new Date("2026-12-09T17:00:00Z"),
  lectureHallId: 4,
  lectureHallName: "MW0001",
  scheduledLectureHallId: 4,
  scheduledLectureHallName: "MW0001",
  seriesIdentifier: "",
  streamKey: "k",
  chatEnabled: false,
  private: false,
  liveNow: false,
  recording: false,
  past: false,
  converting: false,
  vodVersions: [],
  durationSeconds: 0,
  files: [],
  transcodingProgresses: [],
  videoSections: [],
  ...over,
});

const allHalls = [
  { id: 4, name: "MW0001" },
  { id: 5, name: "MW2001" },
];

function editor(l: CourseLecture, canChangeHall = false, halls = allHalls) {
  return mount(LectureEditor, {
    props: {
      lecture: l,
      seriesCount: 0,
      halls,
      canChangeHall,
      courseId: 1,
      courseSlug: "c",
      targetCourses: [],
    },
    global: { stubs: { LectureContent: true, LectureCopyForm: true, StreamKeyInfo: true } },
  });
}

const hallSelect = "#lecture-7-hall";
const options = (w: ReturnType<typeof editor>) => w.findAll(`${hallSelect} option`).map((o) => o.text());

beforeEach(() => {
  api.updateLecture.mockReset().mockResolvedValue(undefined);
  api.updateLectureSeries.mockReset().mockResolvedValue(undefined);
});

describe("LectureEditor's lecture hall", () => {
  it("offers a server administrator every hall", () => {
    expect(options(editor(lecture(), true))).toEqual(["None (self-streamed)", "MW0001", "MW2001"]);
  });

  it("offers a server administrator self-streaming before the halls have loaded", () => {
    expect(options(editor(lecture(), true, []))).toEqual(["None (self-streamed)", "MW0001"]);
  });

  it("offers a lecturer only the scheduled hall and self-streaming", () => {
    expect(options(editor(lecture()))).toEqual(["None (self-streamed)", "MW0001"]);
  });

  it("lets a lecturer switch a self-streamed lecture back to its scheduled hall", async () => {
    const w = editor(lecture({ lectureHallId: 0, lectureHallName: "" }));
    expect(options(w)).toEqual(["None (self-streamed)", "MW0001"]);

    await w.get(hallSelect).setValue("4");
    await w.get(`form:has(${hallSelect})`).trigger("submit");
    await flushPromises();
    expect(api.updateLecture).toHaveBeenCalledWith(1, 7, { lectureHallId: 4 });
  });

  it("shows a lecture without a scheduled hall read-only to a lecturer", () => {
    const w = editor(lecture({ lectureHallId: 0, lectureHallName: "", scheduledLectureHallId: 0, scheduledLectureHallName: "" }));
    expect(w.find(hallSelect).exists()).toBe(false);
    expect(w.text()).toContain("please contact ITO-Multimedia");
  });
});
