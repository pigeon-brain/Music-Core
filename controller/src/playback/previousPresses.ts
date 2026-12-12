/** Serialize a burst so each skipped item uses the preceding server receipt. */
export class PreviousPresses<T> {
  private pending = 0;
  private draining: Promise<T> | null = null;

  get active() { return this.draining !== null; }

  press(run: (drain: () => Promise<T>) => Promise<T>, step: (first: boolean) => Promise<T>) {
    if (this.draining) {
      this.pending++;
      return this.draining;
    }
    const result = run(async () => {
      let value = await step(true);
      while (this.pending > 0) {
        this.pending--;
        value = await step(false);
      }
      return value;
    });
    this.draining = result.finally(() => {
      this.draining = null;
      this.pending = 0;
    });
    return this.draining;
  }
}
