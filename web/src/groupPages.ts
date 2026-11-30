import { reactive } from 'vue';

export interface GroupPage {
  number: number;
  size: number;
  total: number;
  start: number;
  end: number;
}

export function useGroupPages() {
  const settings = reactive(new Map<number, { number: number; size: number }>());

  function pageFor(id: number, total: number): GroupPage {
    const pref = settings.get(id) ?? { number: 1, size: 20 };
    const number = Math.min(pref.number, Math.max(1, Math.ceil(total / pref.size)));
    const start = (number - 1) * pref.size;
    return { number, size: pref.size, total, start, end: Math.min(start + pref.size, total) };
  }

  function setPage(id: number, number: number, size: number) {
    settings.set(id, { number, size });
  }

  function resetPages() {
    for (const pref of settings.values()) pref.number = 1;
  }

  return { pageFor, setPage, resetPages };
}
