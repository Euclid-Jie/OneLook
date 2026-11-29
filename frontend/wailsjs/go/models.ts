export namespace main {
	
	export class CalendarView {
	    id: string;
	    source: string;
	    url: string;
	    displayName: string;
	    color: string;
	    colorOverride: string;
	    isRead: boolean;
	    isWrite: boolean;
	    lastSyncAt: number;
	    lastError: string;
	
	    static createFrom(source: any = {}) {
	        return new CalendarView(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.source = source["source"];
	        this.url = source["url"];
	        this.displayName = source["displayName"];
	        this.color = source["color"];
	        this.colorOverride = source["colorOverride"];
	        this.isRead = source["isRead"];
	        this.isWrite = source["isWrite"];
	        this.lastSyncAt = source["lastSyncAt"];
	        this.lastError = source["lastError"];
	    }
	}
	export class ConnectionResult {
	    ok: boolean;
	    message: string;
	
	    static createFrom(source: any = {}) {
	        return new ConnectionResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.ok = source["ok"];
	        this.message = source["message"];
	    }
	}
	export class ImportResult {
	    created: number;
	    skipped: number;
	    materialized: number;
	
	    static createFrom(source: any = {}) {
	        return new ImportResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.created = source["created"];
	        this.skipped = source["skipped"];
	        this.materialized = source["materialized"];
	    }
	}
	export class OccurrenceView {
	    id: string;
	    seriesId: string;
	    title: string;
	    notes?: string;
	    location: string;
	    slotDate: string;
	    startMs: number;
	    endMs: number;
	    allDay: boolean;
	    status: string;
	    skipReason?: string;
	    projectId: string;
	    phoneDeletedAt?: number;
	    source: string;
	    calendarId?: string;
	    readOnly: boolean;
	    defaultStartMs: number;
	    defaultEndMs: number;
	
	    static createFrom(source: any = {}) {
	        return new OccurrenceView(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.seriesId = source["seriesId"];
	        this.title = source["title"];
	        this.notes = source["notes"];
	        this.location = source["location"];
	        this.slotDate = source["slotDate"];
	        this.startMs = source["startMs"];
	        this.endMs = source["endMs"];
	        this.allDay = source["allDay"];
	        this.status = source["status"];
	        this.skipReason = source["skipReason"];
	        this.projectId = source["projectId"];
	        this.phoneDeletedAt = source["phoneDeletedAt"];
	        this.source = source["source"];
	        this.calendarId = source["calendarId"];
	        this.readOnly = source["readOnly"];
	        this.defaultStartMs = source["defaultStartMs"];
	        this.defaultEndMs = source["defaultEndMs"];
	    }
	}
	export class OverrideRequest {
	    startMs: number;
	    endMs: number;
	    allDay: boolean;
	
	    static createFrom(source: any = {}) {
	        return new OverrideRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.startMs = source["startMs"];
	        this.endMs = source["endMs"];
	        this.allDay = source["allDay"];
	    }
	}
	export class ProjectRequest {
	    name: string;
	    color: string;
	    sortOrder: number;
	    isArchived: boolean;
	
	    static createFrom(source: any = {}) {
	        return new ProjectRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.name = source["name"];
	        this.color = source["color"];
	        this.sortOrder = source["sortOrder"];
	        this.isArchived = source["isArchived"];
	    }
	}
	export class ProjectView {
	    id: string;
	    name: string;
	    color: string;
	    sortOrder: number;
	    isArchived: boolean;
	    seriesCount: number;
	    isUngrouped?: boolean;
	
	    static createFrom(source: any = {}) {
	        return new ProjectView(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.name = source["name"];
	        this.color = source["color"];
	        this.sortOrder = source["sortOrder"];
	        this.isArchived = source["isArchived"];
	        this.seriesCount = source["seriesCount"];
	        this.isUngrouped = source["isUngrouped"];
	    }
	}
	export class SeriesRequest {
	    title: string;
	    notes: string;
	    category: string;
	    projectId?: string;
	    rrule: string;
	    startDate: string;
	    defaultTime: string;
	    durationMinutes: number;
	    allDay: boolean;
	    timezone: string;
	
	    static createFrom(source: any = {}) {
	        return new SeriesRequest(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.title = source["title"];
	        this.notes = source["notes"];
	        this.category = source["category"];
	        this.projectId = source["projectId"];
	        this.rrule = source["rrule"];
	        this.startDate = source["startDate"];
	        this.defaultTime = source["defaultTime"];
	        this.durationMinutes = source["durationMinutes"];
	        this.allDay = source["allDay"];
	        this.timezone = source["timezone"];
	    }
	}
	export class SeriesSummary {
	    id: string;
	    title: string;
	    projectId: string;
	    rrule: string;
	    isActive: boolean;
	
	    static createFrom(source: any = {}) {
	        return new SeriesSummary(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.title = source["title"];
	        this.projectId = source["projectId"];
	        this.rrule = source["rrule"];
	        this.isActive = source["isActive"];
	    }
	}
	export class SeriesView {
	    id: string;
	    title: string;
	    notes: string;
	    category: string;
	    projectId: string;
	    projectName: string;
	    rrule: string;
	    startDate: string;
	    defaultTime: string;
	    durationMinutes: number;
	    allDay: boolean;
	    timezone: string;
	    isActive: boolean;
	    preview: OccurrenceView[];
	
	    static createFrom(source: any = {}) {
	        return new SeriesView(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.id = source["id"];
	        this.title = source["title"];
	        this.notes = source["notes"];
	        this.category = source["category"];
	        this.projectId = source["projectId"];
	        this.projectName = source["projectName"];
	        this.rrule = source["rrule"];
	        this.startDate = source["startDate"];
	        this.defaultTime = source["defaultTime"];
	        this.durationMinutes = source["durationMinutes"];
	        this.allDay = source["allDay"];
	        this.timezone = source["timezone"];
	        this.isActive = source["isActive"];
	        this.preview = this.convertValues(source["preview"], OccurrenceView);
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
	export class Settings {
	    wecomUrl: string;
	    wecomUsername: string;
	    icloudUrl: string;
	    icloudUsername: string;
	    writeCalendarId: string;
	    syncIntervalMinutes: number;
	    readWindowWeeks: number;
	    windowDays: number;
	    launchAtStartup: boolean;
	    theme: string;
	    autostartPending: boolean;
	    readCalendarIds: string[];
	    wecomPassword?: string;
	    icloudPassword?: string;
	    wecomPasswordStored: boolean;
	    icloudPasswordStored: boolean;
	
	    static createFrom(source: any = {}) {
	        return new Settings(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.wecomUrl = source["wecomUrl"];
	        this.wecomUsername = source["wecomUsername"];
	        this.icloudUrl = source["icloudUrl"];
	        this.icloudUsername = source["icloudUsername"];
	        this.writeCalendarId = source["writeCalendarId"];
	        this.syncIntervalMinutes = source["syncIntervalMinutes"];
	        this.readWindowWeeks = source["readWindowWeeks"];
	        this.windowDays = source["windowDays"];
	        this.launchAtStartup = source["launchAtStartup"];
	        this.theme = source["theme"];
	        this.autostartPending = source["autostartPending"];
	        this.readCalendarIds = source["readCalendarIds"];
	        this.wecomPassword = source["wecomPassword"];
	        this.icloudPassword = source["icloudPassword"];
	        this.wecomPasswordStored = source["wecomPasswordStored"];
	        this.icloudPasswordStored = source["icloudPasswordStored"];
	    }
	}
	export class SyncStatus {
	    state: string;
	    lastSyncAt: number;
	    lastError: string;
	    pendingChanges: number;
	    warnings: string[];
	
	    static createFrom(source: any = {}) {
	        return new SyncStatus(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.state = source["state"];
	        this.lastSyncAt = source["lastSyncAt"];
	        this.lastError = source["lastError"];
	        this.pendingChanges = source["pendingChanges"];
	        this.warnings = source["warnings"];
	    }
	}
	export class UpdateSeriesResult {
	    series: SeriesView;
	    warnings: string[];
	
	    static createFrom(source: any = {}) {
	        return new UpdateSeriesResult(source);
	    }
	
	    constructor(source: any = {}) {
	        if ('string' === typeof source) source = JSON.parse(source);
	        this.series = this.convertValues(source["series"], SeriesView);
	        this.warnings = source["warnings"];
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

