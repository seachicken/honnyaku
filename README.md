# Honnyaku

A terminal translation UI and language server for translating text with AI as you write.

Honnyaku automatically translates your text after a brief pause in editing, bringing translation into your editor through the Language Server Protocol (LSP).

## Motivation

Translating while writing often means copying text into another tool and repeating the process after every revision. Honnyaku aims to make translation part of the writing flow, with automatic updates as your file changes.

## Installation

```sh
go install github.com/seachicken/honnyaku@latest
```

## Usage

```sh
honnyaku          # Start the translation TUI
honnyaku --server # Start the language server (LSP)
```

## FAQ

### Why the name "Honnyaku"?

Honnyaku is named after "Honyaku Konnyaku," a gadget from Doraemon that lets you understand other languages.
