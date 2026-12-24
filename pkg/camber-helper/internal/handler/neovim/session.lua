local channel, path, max_file_bytes, line = ...
local buf = vim.api.nvim_get_current_buf()
if line > 0 then
  vim.api.nvim_win_set_cursor(0, { math.min(line, vim.api.nvim_buf_line_count(buf)), 0 })
end
local uv = vim.uv or vim.loop
local function identity()
  local stat = uv.fs_stat(path)
  return stat and { stat.dev, stat.ino, stat.size, stat.mtime.sec, stat.mtime.nsec }
end
local last_write = identity()
local write_conflict = "This file changed on disk. Reopen it to load the latest version."
if last_write and last_write[3] == 0 then
  vim.bo[buf].endofline = false
end

local last_tick, last_eol, last_format, last_clean_contents
local saved_contents
local last_errmsg = vim.v.errmsg
local command_error, pending_write_error
local error_sequence = 0
local cursor_option, cursor_shapes, cursor_default
local function cursor_style(mode)
  local option = vim.o.guicursor
  if option == "" then return "block" end
  if option ~= cursor_option then
    cursor_option, cursor_shapes, cursor_default = option, {}, "block"
    for rule in option:lower():gmatch("[^,]+") do
      local modes, styles = rule:match("^([^:]+):(.+)$")
      for style in (styles or ""):gmatch("[^-]+") do
        if style == "block" or style:match("^ver%d+$") or style:match("^hor%d+$") then
          for target in modes:gmatch("[^-]+") do
            if target == "a" then
              cursor_shapes, cursor_default = {}, style
            else
              cursor_shapes[target] = style
            end
          end
        end
      end
    end
  end

  local key = mode:sub(1, 1)
  if key == "v" or key == "V" or key == "\22" or key == "s" or key == "S" or key == "\19" then
    if vim.o.selection == "exclusive" and cursor_shapes.ve then return cursor_shapes.ve end
    key = "v"
  elseif key == "R" then
    key = "r"
  elseif mode:sub(1, 2) == "no" then
    key = "o"
  elseif mode:sub(1, 2) == "cr" then
    key = "cr"
  elseif key ~= "i" and key ~= "c" and key ~= "t" then
    key = "n"
  end
  return cursor_shapes[key] or cursor_default
end

local function snapshot(full)
  local win = vim.api.nvim_get_current_win()
  if vim.api.nvim_win_get_buf(win) ~= buf then
    return { error = "Neovim switched buffers. Return to the file in Neovim or reopen the tab." }
  end
  local cursor = vim.api.nvim_win_get_cursor(win)
  local mode = vim.api.nvim_get_mode().mode
  local errmsg = vim.v.errmsg
  local message = pending_write_error or (errmsg ~= last_errmsg and errmsg ~= "" and errmsg)
  pending_write_error = nil
  last_errmsg = errmsg
  if message then
    error_sequence = error_sequence + 1
    command_error = { sequence = error_sequence, message = message }
  end
  local tick, eol, format = vim.b[buf].changedtick, vim.bo[buf].endofline, vim.bo[buf].fileformat
  local modified = vim.bo[buf].modified
  local clean_contents = not modified and saved_contents or nil
  local contents
  if full or tick ~= last_tick or eol ~= last_eol or format ~= last_format or clean_contents ~= last_clean_contents then
    contents = clean_contents
    if not contents then
      local separator = ({ dos = "\r\n", mac = "\r" })[format] or "\n"
      contents = table.concat(vim.api.nvim_buf_get_lines(buf, 0, -1, true), separator)
      if eol then contents = contents .. separator end
      if vim.bo[buf].bomb then contents = "\239\187\191" .. contents end
    end
    last_tick, last_eol, last_format, last_clean_contents = tick, eol, format, clean_contents
  end

  local anchor
  if mode == "v" or mode == "V" or mode == "\22" then
    local pos = vim.fn.getpos("v")
    anchor = { line = pos[2], byte = pos[3] - 1 }
  end
  return {
    contents = contents,
    modified = modified,
    number = vim.wo[win].number,
    relative = vim.wo[win].relativenumber,
    cursor = { line = cursor[1], byte = cursor[2] },
    cursor_style = cursor_style(mode),
    anchor = anchor,
    mode = mode,
    command_line = mode:sub(1, 1) == "c" and (vim.fn.getcmdtype() .. vim.fn.getcmdline()) or "",
    command_error = command_error,
  }
end

-- A revision-zero watch is a synchronization point, including after nvim_input.
-- Wait for the helper to publish the complete buffer before answering the RPC.
_G.camber_editor_sync = function()
  local state = snapshot(true)
  if state.error then error(state.error) end
  vim.rpcrequest(channel, "camber_editor_state", state)
end

local scheduled = false
local function notify()
  if scheduled then return end
  scheduled = true
  vim.schedule(function()
    scheduled = false
    vim.rpcnotify(channel, "camber_editor_state", snapshot())
  end)
end
local group = vim.api.nvim_create_augroup("CamberEditor", { clear = true })
vim.api.nvim_create_autocmd({
  "CursorMoved", "CursorMovedI", "TextChanged", "TextChangedI", "TextChangedP",
  "ModeChanged", "OptionSet", "WinEnter", "BufEnter", "CmdlineChanged", "CmdlineLeave",
}, { group = group, callback = notify })
vim.on_key(notify, vim.api.nvim_create_namespace("CamberEditor"))
_G.camber_editor_write_conflicted = function()
  if vim.deep_equal(last_write, identity()) then return false end
  pending_write_error = write_conflict
  notify()
  return true
end
vim.api.nvim_create_autocmd("BufWritePre", {
  group = group,
  buffer = buf,
  -- A Lua callback error is reported but does not stop the write. An Ex
  -- exception aborts it before Neovim asks about overwriting the changed file.
  command = "if v:lua.camber_editor_write_conflicted() | throw " .. vim.fn.string(write_conflict) .. " | endif",
})
vim.api.nvim_create_autocmd("BufWritePost", {
  group = group,
  buffer = buf,
  callback = function(event)
    local written = uv.fs_realpath(event.file)
    if not written or written ~= uv.fs_realpath(path) then return end
    last_write = identity()
    -- A clean buffer should mirror what Neovim wrote, including a final
    -- newline added by 'fixendofline' without changing 'endofline'.
    saved_contents = nil
    if last_write and last_write[3] <= max_file_bytes then
      local fd = uv.fs_open(path, "r", 0)
      if fd then
        saved_contents = uv.fs_read(fd, max_file_bytes + 1, 0)
        uv.fs_close(fd)
      end
    end
    notify()
  end,
})
vim.api.nvim_create_autocmd("VimLeavePre", {
  group = group,
  callback = function()
    -- A scheduled notification can be lost when the process exits immediately after :wq.
    vim.rpcrequest(channel, "camber_editor_exit", snapshot(true))
  end,
})

_G.camber_editor_command = function(action, deadline_ms)
  local seconds, microseconds = uv.gettimeofday()
  -- A deferred RPC can arrive after the user has already seen a timeout.
  if seconds * 1000 + microseconds / 1000 >= deadline_ms then
    return "The Neovim command timed out."
  end
  if vim.api.nvim_get_current_buf() ~= buf then
    return "Neovim is no longer editing this file."
  end
  local command = ({ save = vim.cmd.write, undo = vim.cmd.undo, redo = vim.cmd.redo })[action]
  if not command then return "Unknown Neovim command." end
  local ok, err = pcall(command)
  vim.rpcnotify(channel, "camber_editor_state", snapshot())
  return ok and "" or tostring(err)
end

return snapshot()
