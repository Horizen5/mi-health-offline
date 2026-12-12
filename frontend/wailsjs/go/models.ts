export namespace main {
	
	export class AppStatus {
	    logged_in: boolean;
	    expired: boolean;
	    user_id: string;
	    region: string;
	    saved_at: string;
	    exe_dir: string;
	    data_dir: string;
	    config_path: string;
	    db_path: string;
	    db_rows: number;
	    syncing: boolean;
	    last_sync: string;
	    version: string;
	
	    static createFrom(source: any = {}) {
	        return new AppStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.logged_in = source["logged_in"];
	        this.expired = source["expired"];
	        this.user_id = source["user_id"];
	        this.region = source["region"];
	        this.saved_at = source["saved_at"];
	        this.exe_dir = source["exe_dir"];
	        this.data_dir = source["data_dir"];
	        this.config_path = source["config_path"];
	        this.db_path = source["db_path"];
	        this.db_rows = source["db_rows"];
	        this.syncing = source["syncing"];
	        this.last_sync = source["last_sync"];
	        this.version = source["version"];
	    }
	}
	export class LogEntry {
	    time: string;
	    level: string;
	    text: string;
	
	    static createFrom(source: any = {}) {
	        return new LogEntry(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.time = source["time"];
	        this.level = source["level"];
	        this.text = source["text"];
	    }
	}
	export class LoginState {
	    status: string;
	    message: string;
	    user_id: string;
	    logged_in: boolean;
	    login_url: string;
	
	    static createFrom(source: any = {}) {
	        return new LoginState(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.status = source["status"];
	        this.message = source["message"];
	        this.user_id = source["user_id"];
	        this.logged_in = source["logged_in"];
	        this.login_url = source["login_url"];
	    }
	}
	export class QRInfo {
	    image: string;
	    login_url: string;
	    expires_in: number;
	
	    static createFrom(source: any = {}) {
	        return new QRInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.image = source["image"];
	        this.login_url = source["login_url"];
	        this.expires_in = source["expires_in"];
	    }
	}
	export class SettingsInfo {
	    db_path: string;
	    db_dir: string;
	    db_size: number;
	    data_dir: string;
	    sync_dir: string;
	    config_dir: string;
	    root_dir: string;
	    rows: number;
	    dates: number;
	    version: string;
	    migrated_at: string;
	    desktop: string;
	    moved?: boolean;
	
	    static createFrom(source: any = {}) {
	        return new SettingsInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.db_path = source["db_path"];
	        this.db_dir = source["db_dir"];
	        this.db_size = source["db_size"];
	        this.data_dir = source["data_dir"];
	        this.sync_dir = source["sync_dir"];
	        this.config_dir = source["config_dir"];
	        this.root_dir = source["root_dir"];
	        this.rows = source["rows"];
	        this.dates = source["dates"];
	        this.version = source["version"];
	        this.migrated_at = source["migrated_at"];
	        this.desktop = source["desktop"];
	        this.moved = source["moved"];
	    }
	}
	export class SyncState {
	    running: boolean;
	    percent: number;
	    stage: string;
	    ok: boolean;
	    err: string;
	    days: number;
	    increment: boolean;
	    truncated: string[];
	    started_at: string;
	    last_sync: string;
	    imported: boolean;
	    new_records: number;
	
	    static createFrom(source: any = {}) {
	        return new SyncState(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.running = source["running"];
	        this.percent = source["percent"];
	        this.stage = source["stage"];
	        this.ok = source["ok"];
	        this.err = source["err"];
	        this.days = source["days"];
	        this.increment = source["increment"];
	        this.truncated = source["truncated"];
	        this.started_at = source["started_at"];
	        this.last_sync = source["last_sync"];
	        this.imported = source["imported"];
	        this.new_records = source["new_records"];
	    }
	}
	export class UserProfile {
	    logged_in: boolean;
	    user_id: string;
	    nickname: string;
	    avatar: string;
	    avatar_url: string;
	    source: string;
	    has_avatar: boolean;
	
	    static createFrom(source: any = {}) {
	        return new UserProfile(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.logged_in = source["logged_in"];
	        this.user_id = source["user_id"];
	        this.nickname = source["nickname"];
	        this.avatar = source["avatar"];
	        this.avatar_url = source["avatar_url"];
	        this.source = source["source"];
	        this.has_avatar = source["has_avatar"];
	    }
	}

}

export namespace mifit {
	
	export class FileInfo {
	    name: string;
	    bytes: number;
	    count: number;
	
	    static createFrom(source: any = {}) {
	        return new FileInfo(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.bytes = source["bytes"];
	        this.count = source["count"];
	    }
	}
	export class SyncWindow {
	    start_date: string;
	    end_date: string;
	    start_ts: number;
	    end_ts: number;
	    days: number;
	
	    static createFrom(source: any = {}) {
	        return new SyncWindow(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.start_date = source["start_date"];
	        this.end_date = source["end_date"];
	        this.start_ts = source["start_ts"];
	        this.end_ts = source["end_ts"];
	        this.days = source["days"];
	    }
	}
	export class Manifest {
	    schema_version: number;
	    app: string;
	    user_id: string;
	    region: string;
	    synced_at: string;
	    window: SyncWindow;
	    incremental: boolean;
	    counts: Record<string, number>;
	    files: FileInfo[];
	    errors: string[];
	    truncated: string[];
	
	    static createFrom(source: any = {}) {
	        return new Manifest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.schema_version = source["schema_version"];
	        this.app = source["app"];
	        this.user_id = source["user_id"];
	        this.region = source["region"];
	        this.synced_at = source["synced_at"];
	        this.window = this.convertValues(source["window"], SyncWindow);
	        this.incremental = source["incremental"];
	        this.counts = source["counts"];
	        this.files = this.convertValues(source["files"], FileInfo);
	        this.errors = source["errors"];
	        this.truncated = source["truncated"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}
	export class SyncResult {
	    ok: boolean;
	    user_id: string;
	    started_at: string;
	    finished_at: string;
	    elapsed_ms: number;
	    window: SyncWindow;
	    incremental: boolean;
	    counts: Record<string, number>;
	    files: FileInfo[];
	    errors: string[];
	    truncated: string[];
	    data_dir: string;
	
	    static createFrom(source: any = {}) {
	        return new SyncResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ok = source["ok"];
	        this.user_id = source["user_id"];
	        this.started_at = source["started_at"];
	        this.finished_at = source["finished_at"];
	        this.elapsed_ms = source["elapsed_ms"];
	        this.window = this.convertValues(source["window"], SyncWindow);
	        this.incremental = source["incremental"];
	        this.counts = source["counts"];
	        this.files = this.convertValues(source["files"], FileInfo);
	        this.errors = source["errors"];
	        this.truncated = source["truncated"];
	        this.data_dir = source["data_dir"];
	    }
	
		convertValues(a: any, classs: any, asMap: boolean = false): any {
		    if (!a) {
		        return a;
		    }
		    if (a.slice && a.map) {
		        return (a as any[]).map(elem => this.convertValues(elem, classs));
		    } else if ("object" === typeof a) {
		        if (asMap) {
		            for (const key of Object.keys(a)) {
		                a[key] = new classs(a[key]);
		            }
		            return a;
		        }
		        return new classs(a);
		    }
		    return a;
		}
	}

}

