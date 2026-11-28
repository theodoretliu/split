import {
  action,
  comparer,
  computed,
  IReactionDisposer,
  makeAutoObservable,
  reaction,
  runInAction,
} from "mobx";
import { debounce } from "lodash";
import { calculate } from "src/calculate";

export interface Item {
  name: string;
  price?: number;
  unparsedPrice?: string;
  splitters: Set<string>;
}

export interface ValidatedItem extends Item {
  valid: boolean;
}

export class SplitStore {
  splits: Split[] = [];

  constructor() {
    makeAutoObservable(this);
  }

  // A split that exists only in this tab until its first edit is saved, at
  // which point updateSplit creates it on the server and it gets an id.
  newDraft = () => {
    const split = new Split(this);
    split.readOnly = false;
    return split;
  };

  fetchSplit = async (id: string) => {
    if (this.getSplit(id)) {
      return;
    }
    const response = await fetch(`/api/splits/${id}`, {
      method: "GET",
      headers: { "Content-Type": "application/json" },
    });
    const json = await response.json();

    runInAction(() => {
      const split = new Split(this);
      split.updateFromJson(json.id, json.data, json.read_only);
      this.splits.push(split);
    });
  };

  updateSplit = async (split: Split) => {
    if (!split.id && !split.creating) {
      // First save of a draft creates it, with its data.
      split.creating = this.createSplit(split);
      await split.creating;
      return;
    }
    if (split.creating) {
      // A save made while the draft is being created waits for the id, then
      // sends its (newer) data as a normal update.
      await split.creating.catch(() => {});
    }
    if (!split.id) {
      return; // creation failed; the next edit tries again
    }
    await fetch(`/api/splits/${split.id}`, {
      method: "PUT",
      headers: {
        "Content-Type": "application/json",
      },
      body: JSON.stringify({
        data: split.asJSON,
      }),
    });
  };

  private createSplit = async (split: Split) => {
    try {
      const response = await fetch("/api/splits", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ data: split.asJSON }),
      });
      if (!response.ok) {
        throw new Error(`creating split: ${response.status}`);
      }
      const { id } = await response.json();
      runInAction(() => {
        split.id = id;
        this.splits.push(split);
      });
    } finally {
      split.creating = undefined;
    }
  };

  getSplit = (id: string) => {
    return this.splits.find((split) => split.id === id);
  };
}

export class Split {
  id: string = "";
  venmo: string = "";
  description: string = "";
  items: Array<Item> = [{ name: "", splitters: new Set() }];
  splitters: Set<string> = new Set();
  store: SplitStore;
  readOnly: boolean = true;
  dirty: boolean = false;
  rawTotal: string = "";

  saveHandler: IReactionDisposer;
  creating?: Promise<void>;

  constructor(store: SplitStore) {
    makeAutoObservable(this, { store: false, creating: false });
    this.store = store;

    this.saveHandler = reaction(
      () => this.asJSON,
      debounce(
        action(async (value) => {
          await this.store.updateSplit(this);
          runInAction(() => {
            this.dirty = false;
          });
        }),
        1000
      ),
      { equals: comparer.structural }
    );
  }

  dispose = () => {
    this.saveHandler();
  };

  updateFromJson = (
    id: string,
    {
      venmo,
      total,
      description,
      items,
      splitters,
    }: {
      venmo?: string;
      total?: number;
      description?: string;
      items: {
        name: string;
        price?: number;
        unparsedPrice?: string;
        splitters: Array<string>;
      }[];
      splitters: string[];
    },
    read_only: boolean | undefined
  ) => {
    this.id = id ?? "";
    this.venmo = venmo ?? "";
    this.rawTotal = total?.toString() ?? "";
    this.description = description ?? "";
    this.readOnly = read_only ?? true;

    if (items && items.length > 0) {
      this.items = items.map((item) => ({
        ...item,
        unparsedPrice: item.unparsedPrice ?? item.price?.toString(),
        splitters: new Set(item.splitters),
      }));
    } else {
      this.items = [{ name: "", splitters: new Set() }];
    }
    this.splitters = new Set(splitters ?? []);
  };

  @computed get sortedSplitters() {
    return Array.from(this.splitters).slice().sort();
  }

  @computed get owage() {
    return calculate(
      this.validatedItems,
      this.sortedSplitters,
      this.total || 0
    );
  }

  @computed get sendableItems() {
    return this.items.map((item) => ({
      ...item,
      splitters: Array.from(item.splitters),
    }));
  }

  @computed get validatedItems() {
    return this.items.map((item) => {
      let valid = true;
      if (
        item.unparsedPrice &&
        item.unparsedPrice !== "" &&
        isNaN(Number(item.unparsedPrice ?? ""))
      ) {
        valid = false;
      }

      return {
        ...item,
        valid,
      };
    });
  }

  get asJSON() {
    return {
      venmo: this.venmo,
      description: this.description,
      splitters: Array.from(this.splitters),
      items: this.sendableItems,
      total: this.total,
    };
  }

  createSetField = <T extends any[]>(f: (...args: T) => void) =>
    action((...args: T) => {
      if (this.readOnly) {
        return;
      }

      f(...args);
      this.dirty = true;
    });

  @action setVenmo = this.createSetField((venmo: string) => {
    this.venmo = venmo;
  });

  @action setDescription = this.createSetField((description: string) => {
    this.description = description;
  });

  @action addSplitter = this.createSetField((name: string) => {
    this.splitters.add(name);
  });

  @action removeSplitter = this.createSetField((name: string) => {
    this.splitters.delete(name);
  });

  @action addItem = this.createSetField(() => {
    this.items.push({ name: "", splitters: new Set() });
  });

  @action removeItem = this.createSetField((i: number) => {
    if (i >= 0 && i < this.items.length) {
      this.items.splice(i, 1);
    }
  });

  @action editItemName = this.createSetField((i: number, name: string) => {
    if (i >= 0 && i < this.items.length) {
      this.items[i].name = name;
    }
  });

  @action editItemPrice = this.createSetField(
    (i: number, unparsedPrice: string) => {
      if (i >= 0 && i < this.items.length) {
        this.items[i].unparsedPrice = unparsedPrice;
      }
    }
  );

  @action toggleSplitterOnItem = this.createSetField(
    (i: number, name: string) => {
      if (i >= 0 && i < this.items.length && this.splitters.has(name)) {
        if (this.items[i].splitters.has(name)) {
          this.items[i].splitters.delete(name);
        } else {
          this.items[i].splitters.add(name);
        }
      }
    }
  );

  @action addSplitterToItem = this.createSetField((i: number, name: string) => {
    if (i >= 0 && i < this.items.length && this.splitters.has(name)) {
      this.items[i].splitters.add(name);
    }
  });

  @action removeSplitterFromItem = this.createSetField(
    (i: number, name: string) => {
      if (i >= 0 && i < this.items.length) {
        this.items[i].splitters.delete(name);
      }
    }
  );

  @computed get total() {
    const parsed = Number(this.rawTotal);

    if (isNaN(parsed)) {
      return undefined;
    }

    return parsed;
  }
}

export const store = new SplitStore();
