# File4Base User & Operations Manual (v0.24.0)

Welcome to **File4Base v0.24.0** — a containerized relational database platform combining a Go REST/Data API server, PostgreSQL/MariaDB persistence, a web-based **Server Console** (`/admin/`), and the **File4Base Web Client** (`/`) for building and using custom layouts.

This guide walks end-to-end through a **fresh clean deployment**:

1. **First-time administrator setup** (claiming the one-time setup code, provisioning standard users, creating your first hosted solution, and creating an on-demand backup).
2. **Standard user onboarding & first sign-in** in **File4Base Web Client**.
3. **Day-to-day & subsequent standard-user workflows** (Browse Mode Form View, creating/committing records, Table & List views, sorting, Find Mode operators, and reconnecting on subsequent sessions).

> [!TIP]
> **Video Walkthrough**: Prefer watching the full flow first? Open the basic-usage video included alongside this manual: [File4Base v0.24.0 Basic Usage Walkthrough (MP4)](images/manual-0.24.0/file4base-0.24.0-basic-usage.mp4).

> [!NOTE]
> The screenshots below come directly from a clean `0.24.0` Docker Compose stack running **File4Base Web Client** at `http://localhost:3000/`, **Server Console** at `http://localhost:3000/admin/`, and the API server (`file4base-api:0.24.0`) behind Nginx. Sample credentials used in the screenshots (`admin`, `maria.garcia`, `crm_owner`) are for demonstration only — always use strong, unique credentials in production.

---

## Quick Reference URLs & Roles

| Component | Local URL | Purpose |
| :--- | :--- | :--- |
| **File4Base Web Client** | `http://localhost:3000/` | End-user workspace for opening solutions, browsing, creating, sorting, and finding records (plus solution design when granted `Design`). |
| **File4Base Server Console** | `http://localhost:3000/admin/` | Server administration UI for initial bootstrap, user accounts & privilege grants, hosted solutions overview, and JSON backups. |
| **API Health Endpoint** | `http://localhost:8080/api/v1/health` | JSON health probe reporting API readiness and active version (`0.24.0`). |
| **API Reference** | [`API_REFERENCE.md`](api/API_REFERENCE.md) | Full REST and FileMaker-compatible Data API documentation (record reads, portals, summaries, container streaming). |

---

## Part 1: Fresh Installation & First-Time Administrator Setup

### Step 1.1 — Retrieve the One-Time Setup Code and Create the Primary Admin

When File4Base boots against an empty PostgreSQL or MariaDB metadata schema (`file4base-postgres`), `file4base-api` generates a single-use **Setup code** (formatted as `XXXX-XXXX-XXXX-XXXX`) and logs it on startup:

```bash
docker compose logs file4base-api | grep -i "setup"
```

1. Open **`http://localhost:3000/admin/#/setup`** in your browser.
2. Enter the one-time **Setup code** printed by `file4base-api`.
3. Choose the server administrator **Username** (for example, `admin`), enter and confirm a strong password, and submit the form.

![File4Base Admin First-Run Setup](images/manual-0.24.0/01-admin-first-run-setup.png)

> [!IMPORTANT]
> Completing the first-run setup activates the Server Console administrator (`administer_server`) without requiring any hard-coded seed passwords. Save the admin credentials in your password manager immediately.

---

### Step 1.2 — Verify the Server Console Dashboard

After submitting first-run setup, File4Base signs you into **`http://localhost:3000/admin/#/dashboard`**. Verify:

- **API server**: `v0.24.0`
- **Database engine**: `PostgreSQL` (or `MariaDB` if using the optional compose profile)
- **Hosted solutions**: initially `0` on a clean install

![File4Base Server Console Dashboard](images/manual-0.24.0/02-admin-dashboard.png)

---

### Step 1.3 — Create Standard User Accounts and Privilege Grants

Before inviting everyday users, create dedicated non-admin accounts under **`/admin/#/accounts`**:

1. Open **Accounts** (`http://localhost:3000/admin/#/accounts`) and create the new user (for example, `maria.garcia`).
2. Leave **Server administrator (`administer_server`)** **unchecked** so standard users cannot access `/admin/`.
   *(Note: `/admin/#/accounts` assigns the user's password directly on creation; there is no `"Must be changed at next sign-in"` flag in the web account dialog.)*
3. Under **Solution access**, add a row for **`All solutions (default)`** (or select a specific solution once created) and assign:
   - **Access level**: **`Read & write`** (`read_write`)
   - **Extended privileges**: enable **`Desktop & web client`**, **`Export`**, and **`Import`**, while keeping **`Design` unchecked** for standard users.
4. Click **`Save the access`**.
5. *(Recommended for administrators who also build layouts)* Open your **`admin`** account in `/admin/#/accounts` and add a grant for **`All solutions (default)`** with **`Full (owner)`** access (`Desktop & web client`, `Export`, `Import`, and **`Design`** all checked).

![Standard User Account and Solution Privileges](images/manual-0.24.0/03-admin-create-standard-user.png)

---

### Step 1.4 — Provision and Seed Your First Hosted Solution (`CRM Demo`)

Once user grants are ready, create your first database solution in **File4Base Web Client** (`http://localhost:3000/`):

1. Open `http://localhost:3000/`. If the **File4Base Connect & Login** modal opens on an empty instance, dismiss it or click **`+ New Solution...`**.
   > [!NOTE]
   > When `ALLOW_PUBLIC_DATABASE_CREATION=false` (recommended for hardened production environments), only authorized owners can create additional databases after bootstrap. On a brand-new server with zero hosted solutions yet, temporarily set `ALLOW_PUBLIC_DATABASE_CREATION=true` in `.env` (`docker compose up -d api`) while creating the first solution, then restore `ALLOW_PUBLIC_DATABASE_CREATION=false` immediately afterward.
2. In **New Database Solution**, fill in:
   - **Solution Name**: `CRM Demo`
   - **Base File Name**: `crm_demo.f4p`
   - **Database Name**: `crm_demo`
   - **User / Password**: use a dedicated local solution bootstrap credential (for example, `crm_owner` — distinct from server account names like `admin` to prevent a `409 name_collision` error).
   - Keep **Create physical database in PostgreSQL if it does not exist** checked, then click **Create & Save Solution**.
3. Open **Manage Database...** -> **Tables** (`+ Create First Table`), create a `Customers` table (`customers` in SQL), and add your schema fields:
   - `CustomerCode` (`Text`)
   - `FullName` (`Text`)
   - `Company` (`Text`)
   - `Email` (`Text`)
   - `Status` (`Text`)
   - `AnnualValue` (`Number`)
4. Return to **Browse Mode**, add starter records using **`+ New`**, and verify green **`Saved`** status next to the record navigator.

![Creating and Populating CRM Demo Solution](images/manual-0.24.0/04-create-crm-solution.png)

---

### Step 1.5 — Inspect Hosted Solutions & Create an On-Demand Backup

Back in **`http://localhost:3000/admin/#/solutions`**:

1. Confirm **`crm_demo`** appears under **Hosted solutions** with **State: `open`**.
2. Click **`Inspect`** to verify engine metadata (`Engine: postgres · Tables: 1 · Layouts: 1 · Total records: 4 · Status: healthy`).
3. Click **`Back up`**, enter a short note (for example, `Initial CRM Demo backup`), and click **`Create backup`** to generate a portable snapshot (`bkp_crm_demo_<timestamp>.f4b.json`).
4. Before testing from a standard user account in the same browser, click **`Sign out`** in the Server Console.

![Hosted Solutions Overview and Backups](images/manual-0.24.0/05-admin-solutions-and-backups.png)

---

## Part 2: Standard User Guide — First-Time Sign-In

When a standard user (`maria.garcia`) opens **File4Base Web Client** (`http://localhost:3000/`) for the first time:

1. The **File4Base Connect & Login (`v0.24.0`)** dialog appears automatically (**`Select Database or Load Solution from Disk`**).
2. Confirm **API Server URL** (`http://localhost:3000` when served through the unified Nginx entrypoint).
3. Under **PROJECT / DATABASE**, select **`crm_demo`**.
4. Under **USER CREDENTIALS**, enter:
   - **Username**: `maria.garcia`
   - **Password**: user password assigned by the administrator (always required).
5. Click **`Connect & Sign In`**.

![Standard User First Sign-In Dialog](images/manual-0.24.0/06-standard-user-first-signin.png)

---

## Part 3: Standard User Daily Workflow & Subsequent Sessions

### 3.1 — Browsing Records in Form View & Checking Active Permissions

After signing in, `maria.garcia` lands in **Browse Mode** (`Form` view active in **`Form | List | Table`**):

- **Top Toolbar**: Record counter (`Record 1 of 4`, `4 records · Unsorted`), sync badge (green **`Saved`**), and record actions (**`+ New`**, **`Duplicate`**, **`Delete`**, **`Find`**, **`Sort`**, **`Show All`**).
- **Left Sidebar**: **`LAYOUT`** dropdown (`Customers Form`) for switching layouts authorized for the user.
- **Bottom Status Bar**: Displays current zoom (`100`), active mode (**`Browse`**), solution file/database (`crm_demo`), role pill (**`maria.garcia (user)`**), and live connection state (**`Online (PostgreSQL - maria.garcia)`**).

![Standard User Browse Mode Form View](images/manual-0.24.0/07-standard-user-browse-form.png)

---

### 3.2 — Creating, Editing, and Committing Records

Because `maria.garcia` holds **`Read & write`** permissions:

1. Click **`+ New`** in the toolbar (`Record 5 of 5` opens in Form View).
2. Fill in each field:
   - `CustomerCode`: `C-105`
   - `FullName`: `Elena Navarro`
   - `Company`: `Iberia Cloud SL`
   - `Email`: `elena@iberiacloud.es`
   - `Status`: `Active`
   - `AnnualValue`: `48500`
3. Click outside the last input (or press Enter / navigate records) to commit the row to PostgreSQL (`POST /api/v1/data/customers`). Wait until the top indicator reads green **`Saved`**.
4. You can also click **`Duplicate`** to copy an existing record as a template, or **`Delete`** to remove the current record (subject to account delete privileges).

![Standard User Creating and Saving a Record](images/manual-0.24.0/08-standard-user-create-edit-record.png)

---

### 3.3 — Switching Views (`Form | List | Table`) and Sorting Records

To review multiple records side-by-side:

1. Click **`Table`** (or **`List`**) in the top-right **`Form | List | Table`** view switcher.
2. *(Tip after creating records)* Click **`Show All`** if you want to refresh the entire table found set before sorting.
3. Click **`Sort`** to open the **Sort Records** dialog:
   - Pick a field from **`Add a field`** (for example, **`FullName`**).
   - Toggle sort direction (`↑` ascending or `↓` descending), stack secondary tie-breaker fields if desired, or click **`Unsort`** / **`Clear All`**.
   - Click **`Sort`**.
4. The header updates to **`5 records · Sorted by FullName ↑`** and renders every column header with the active sort direction arrow.

![Standard User Table View Sorted by FullName](images/manual-0.24.0/09-standard-user-table-list-view.png)

---

### 3.4 — Searching with Find Mode & Exact-Match Operators

Use **Find Mode** to filter records dynamically against PostgreSQL:

1. Click **`Find`** in the toolbar.
   - The bottom mode indicator changes from **`Browse`** to **`Find`**, **`Records`** becomes **`Requests`**, and the **Find Mode** request editor opens with **`Quick Operators & Formulas`** (`*`, `...`, `-`, `==`, `>`, `<`, `//`, `!`, `= (empty)`, `* (non-empty)`).
2. Type criteria into any field:
   - **Substring search**: plain text such as `Active` matches any value containing `"Active"` (including `Inactive`).
   - **Exact match (`=`)**: prefix with `=` — for example **`=Active`** in **`Status`** — to match strictly `Active`.
   - **Additional requests / Omit**: use **`Omit (NOT)`** or add multiple Find requests (`+`) for OR/exclusion queries.
3. Click **`Perform Find (Enter)`**.
4. The status bar displays the narrowed found set (**`Record 1 of 3`**, **`3 found of 5 · Unsorted`**), keeping only the matching rows (`Ana Martinez`, `Carlos Ruiz`, `Elena Navarro`).
5. Click **`Show All`** at any time to exit the filter and return to all `5` records.

![Standard User Find Mode Filtered Results](images/manual-0.24.0/10-standard-user-find-and-subsequent-signin.png)

---

### 3.5 — Subsequent Sign-Ins & Daily Continuity

Every subsequent session follows a shorter flow:

1. Open **`http://localhost:3000/`** (or reopen your bookmarked URL).
2. **File4Base Connect & Login** automatically connects to the configured API server and lists hosted databases (`crm_demo`).
3. Enter your **Username** (`maria.garcia`) and **Password**, then click **`Connect & Sign In`**.
4. Any records, schema changes, or layouts saved on the server are immediately loaded from PostgreSQL.
5. If an administrator changes your password or updates your solution privileges in `/admin/#/accounts` (`Read-only`, `Read & write`, `Design`, or deactivation), those updated rules apply immediately on your next API request or sign-in.

---

## Part 4: Data API & Integrations (v0.24.0)

External applications and automated tools can also read and write hosted solutions through the File4Base REST API and FileMaker-compatible Data API (`/fmi/data/v1/...`) added and expanded in `0.24.0`:

- **Record reads, `_find`, portals, and summary calculations** with UTC timestamp normalization, `RFC3339Nano` fractional precision, scientific notation (`1.0E+18`) matching reference conformance suites, and UCA collation sorting.
- **Container field streaming** via `/Streaming/MainDB/...` without exposing unauthenticated internal endpoints.
- **Interactive Swagger UI** served by the API documentation assets in [`docs/swagger/`](swagger/) and detailed endpoint contracts in [`docs/api/API_REFERENCE.md`](api/API_REFERENCE.md).

---

## Part 5: Basic Usage Walkthrough Video

The rendered 1080p MP4 walkthrough (`1920×1080`, `H.264 / yuv420p`, `30 fps`, ~46 seconds) narrates all stages visually across 12 chapters:

1. **Title Card** — File4Base v0.24.0 Overview
2. **Chapter 1** — First-Run Setup Code & Admin Creation (`/admin/#/setup`)
3. **Chapter 2** — Server Console Dashboard (`/admin/#/dashboard`)
4. **Chapter 3** — Standard User Account & Privileges (`/admin/#/accounts`)
5. **Chapter 4** — Provisioning & Seeding `CRM Demo` (`crm_demo`)
6. **Chapter 5** — Hosted Solutions Overview & On-Demand Backups
7. **Chapter 6** — Standard User First Sign-In (`maria.garcia`)
8. **Chapter 7** — Browse Mode (Form View) & Role Badges
9. **Chapter 8** — Creating & Committing a New Record (`C-105`)
10. **Chapter 9** — Table View & Sorting by `FullName ↑`
11. **Chapter 10** — Find Mode (`=Active` -> `3 found of 5`)
12. **Closing Card** — Subsequent Daily Sessions & Further Documentation

Watch or download the video directly: [file4base-0.24.0-basic-usage.mp4](images/manual-0.24.0/file4base-0.24.0-basic-usage.mp4).
