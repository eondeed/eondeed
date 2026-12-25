import { cx } from "./core";
import { useMessages } from "./i18n";
import { course, student } from "./i18n/course";

/** 课程署名与产品标识分开。校徽随应用打包，钱包离线时也能显示。 */
export function CourseIdentity({ className }: { className?: string }) {
  const m = useMessages(course);
  return (
    <div className={cx("course-identity", className)}>
      <span className="course-emblem" role="img" aria-label={m.university} title={m.university} />
      <div>
        <p className="font-semibold">{m.work}</p>
        <p className="mt-0.5 flex items-center gap-2.5 text-fg-2">
          <span lang="zh-CN">{student.name}</span>
          <span className="font-mono tracking-wide">{student.number}</span>
        </p>
      </div>
    </div>
  );
}
