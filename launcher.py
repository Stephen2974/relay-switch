"""Entry point for the standalone Windows executable."""

from multiprocessing import freeze_support

if __name__ == "__main__":
    freeze_support()
    from relay.cli import main

    main()
