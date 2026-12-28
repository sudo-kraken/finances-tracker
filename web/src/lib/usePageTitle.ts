import { useEffect } from "react";

/** Keep the document title in sync with the page, like the Jinja blocks did. */
export function usePageTitle(title: string): void {
  useEffect(() => {
    document.title = title;
  }, [title]);
}
