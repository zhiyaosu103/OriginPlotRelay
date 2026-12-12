"""Import a single Excel worksheet through Origin's native reader and Connector."""

import re
import uuid
from pathlib import Path

from server import BridgeError

SHEET_ENTRY = re.compile(r"___DataSheet([1-9][0-9]*)")


def source_sheet(origin, path, selection):
    suffix = uuid.uuid4().hex[:10]
    source_var = "mcpExcelFile" + suffix
    tree_var = "mcpExcelTree" + suffix
    try:
        if not origin.set_lt_str(source_var, str(path)):
            raise BridgeError("excel_source_unavailable", "Origin could not set the Excel source path.")
        origin.lt_exec(f"impFileSel xfname:=impMSExcel fname:={source_var}$ trfiles:={tree_var};")
        info = origin.lt_tree_to_dict(tree_var, add_attributes=True) or {}
    finally:
        origin.lt_delete_tree(tree_var)
        origin.lt_exec(f"del -vs {source_var}$;")

    entries = info.get("file1", {}).get("DataSheets", {})
    sheets = {}
    for key, attributes in entries.items():
        match = SHEET_ENTRY.fullmatch(key)
        if match and isinstance(attributes, dict):
            name = attributes.get("Name")
            if isinstance(name, str) and name:
                sheets[int(match[1]) - 1] = name
    if not sheets:
        raise BridgeError("excel_invalid_file", "Origin could not read worksheet metadata from the Excel workbook.",
                          "verify the workbook can be opened without a password")
    if type(selection) is int:
        chosen = sheets.get(selection)
    else:
        chosen = next((name for name in sheets.values() if name.casefold() == selection.casefold()), None)
    if chosen is None:
        raise BridgeError("excel_sheet_not_found", "The requested worksheet is absent from the Excel workbook.",
                          "check the exact worksheet name or zero-based index")
    return chosen


def select_target(origin, book_name, sheet_name):
    if book_name:
        matches = [book for book in origin.pages("w") if book_name in (book.name, book.lname)]
        if len(matches) > 1:
            raise BridgeError("excel_target_ambiguous", "More than one Origin workbook matches the target.",
                              "specify the unique Origin workbook short name")
        if matches:
            book = matches[0]
            sheets = [sheet for sheet in book if sheet_name in (sheet.name, sheet.lname)] if sheet_name else [book[0]]
            if len(sheets) != 1:
                raise BridgeError("excel_target_not_found", "The specified Origin worksheet could not be uniquely resolved.",
                                  "specify an existing worksheet or choose a new workbook name")
            if any(sheet.has_DC() for sheet in book):
                raise BridgeError("excel_target_connected", "The target workbook already has a Data Connector.",
                                  "choose a workbook without a Data Connector")
            return sheets[0], None
    sheet = origin.new_sheet("w", lname=book_name or "", hidden=True)
    return sheet, sheet.get_book()


def import_excel(origin, path, excel_sheet, book_name=None, sheet_name=None):
    if (not isinstance(path, str) or type(excel_sheet) not in (int, str)
            or any(name is not None and not isinstance(name, str) for name in (book_name, sheet_name))):
        raise BridgeError("invalid_request", "Expected an Excel path, a worksheet selector and optional target names.")
    path = Path(path)
    if not path.is_absolute() or path.suffix.lower() not in (".xlsx", ".xls") or not path.is_file():
        raise BridgeError("excel_invalid_file", "Expected a readable local .xlsx or .xls file.")

    chosen = source_sheet(origin, path, excel_sheet)
    target, created = select_target(origin, book_name, sheet_name)
    try:
        if created and sheet_name:
            try:
                target.name = sheet_name
            except (RuntimeError, ValueError):
                target.lname = sheet_name
        names = target.name, target.lname, target.get_book().lname
        connector = origin.Connector(target, "Excel", keep_DC=False)
        try:
            connector.source = str(path)
            target.set_str("DC.Sel", chosen)
            target.set_str("DC.Script", "")
            previous_sparklines = origin.lt_int("@IMPS")
            try:
                origin.po.LT_set_var("@IMPS", 0)
                status = target.method_int("dc.import", "")
            finally:
                origin.po.LT_set_var("@IMPS", previous_sparklines)
            if status != 0 or target.get_str("DC.Sel") != chosen:
                raise BridgeError("excel_import_failed", f"Origin could not import the selected Excel worksheet (native code {status}).",
                                  "inspect the target and verify the workbook and worksheet selection")
        finally:
            del connector
            target.name, target.lname, target.get_book().lname = names
        return target, chosen
    except Exception:
        if created is not None:
            created.destroy()
        raise
